package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"patchmon-agent/internal/client"
	"patchmon-agent/internal/packages/debianrelease"
)

const (
	// patchTypeReleaseUpgrade moves a Debian host to the next release. The
	// run's package name carries the target codename.
	patchTypeReleaseUpgrade = "release_upgrade"

	releaseUpgradeTimeout   = 3 * time.Hour
	releaseUpgradeBackupDir = "/var/backups/patchmon"
	releaseUpgradeAptDir    = "/etc/apt"
)

// releaseCodenameRe matches a Debian codename sent as a release upgrade target.
var releaseCodenameRe = regexp.MustCompile(`^[a-z]{2,20}$`)

// releaseUpgradeSpace is the free space a release upgrade needs, by path.
var releaseUpgradeSpace = []struct {
	path string
	min  uint64
}{
	{"/var/cache/apt/archives", 2 << 30},
	{"/", 1 << 30},
}

// freeSpace reports free bytes on a path's filesystem; tests replace it.
var freeSpace = freeBytes

// releaseUpgradeAptArgs keep the host's own config files when a package ships
// a new default, so the upgrade never stops at a prompt.
var releaseUpgradeAptArgs = []string{"-y", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}

// releaseUpgradeEnv is the environment for the apt commands of an upgrade.
func releaseUpgradeEnv() []string {
	return append(os.Environ(),
		"DEBIAN_FRONTEND=noninteractive",
		"APT_LISTCHANGES_FRONTEND=none",
		"NEEDRESTART_MODE=a",
		"LC_MESSAGES=C",
	)
}

// runCmd runs one command into the run's log, returning its output.
type runCmd func(ctx context.Context, name string, args ...string) (string, error)

// releaseUpgradePreflight checks the host can be upgraded to target. It
// returns the current codename, or an error explaining the refusal.
func releaseUpgradePreflight(ctx context.Context, run runCmd, note func(string), root, target string) (string, error) {
	host, err := debianrelease.DetectHost(root)
	if err != nil {
		return "", fmt.Errorf("could not read /etc/os-release: %w", err)
	}
	if r := host.Refusal(target); r != "" {
		return "", errors.New(r)
	}
	note(fmt.Sprintf("Host runs Debian %s; upgrading to %s.", host.Codename, target))

	out, err := run(ctx, "dpkg", "--audit")
	if err != nil {
		return "", fmt.Errorf("dpkg --audit failed: %w", err)
	}
	if strings.TrimSpace(out) != "" {
		return "", errors.New("dpkg reports half-installed or broken packages. Fix them (for example with dpkg --configure -a) and try again")
	}
	out, err = run(ctx, "apt-mark", "showhold")
	if err != nil {
		return "", fmt.Errorf("apt-mark showhold failed: %w", err)
	}
	if held := strings.Fields(out); len(held) > 0 {
		return "", fmt.Errorf("packages are on hold and could block the upgrade: %s. Release them with apt-mark unhold and try again", strings.Join(held, ", "))
	}
	for _, s := range releaseUpgradeSpace {
		free, err := freeSpace(filepath.Join(root, s.path))
		if err != nil {
			continue
		}
		if free < s.min {
			return "", fmt.Errorf("not enough free space on %s: %.1f GiB free, %.0f GiB needed", s.path, float64(free)/(1<<30), float64(s.min)/(1<<30))
		}
	}
	note("Checks passed: no broken or held packages, enough free disk space.")
	return host.Codename, nil
}

// noteThirdParty lists the third-party repositories the upgrade leaves out.
func noteThirdParty(note func(string), sum debianrelease.Summary) {
	note(fmt.Sprintf("%d Debian repository entries move to the new release.", sum.Switched))
	if len(sum.ThirdParty) == 0 {
		return
	}
	note("These third-party repositories are turned off during the upgrade and turned back on, unchanged, afterwards. Update them for the new release yourself:")
	for _, tp := range sum.ThirdParty {
		note("  " + tp)
	}
}

// runReleaseUpgrade upgrades a Debian host to the next release, or with
// dryRun simulates it against the new release's repositories without changing
// anything. It reports through the patch run like runPatch.
func runReleaseUpgrade(patchRunID, target string, dryRun bool) error {
	runCtx, cancel := context.WithTimeout(context.Background(), releaseUpgradeTimeout)
	defer cancel()
	// A stop is honoured until the sources switch. After that, stopping apt
	// part way would leave the host half upgraded, so the run carries on.
	stopCtx, stop := context.WithCancel(runCtx)
	defer stop()
	patchRunCancels.Store(patchRunID, stop)
	defer patchRunCancels.Delete(patchRunID)

	httpClient := client.New(cfgManager, logger)
	if err := httpClient.SendPatchOutput(runCtx, patchRunID, "started", "", ""); err != nil {
		logger.WithError(err).Warn("Failed to send patch started to server")
	}
	var fullOutput strings.Builder
	sink := newStreamSink(httpClient, patchRunID, &fullOutput)
	note := func(s string) {
		sink.WriteString("[patchmon] " + s + "\n")
		sink.Flush()
	}
	env := releaseUpgradeEnv()
	run := func(ctx context.Context, name string, args ...string) (string, error) {
		sink.WriteString(formatCmd(name, args...))
		sink.Flush()
		return runStreamingPatchStep(ctx, sink, env, name, args...)
	}

	stepErr := releaseUpgradeSteps(stopCtx, runCtx, run, note, "/", releaseUpgradeAptDir, target, dryRun)

	sink.Flush()
	_, wasStopped := patchRunStopped.LoadAndDelete(patchRunID)
	sink.WriteString(patchRunTrailer(wasStopped, stepErr, dryRun))
	sink.Flush()

	finalCtx, finalCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer finalCancel()
	switch {
	case wasStopped:
		if err := httpClient.SendPatchOutput(finalCtx, patchRunID, "cancelled", fullOutput.String(), "stopped by user"); err != nil {
			logger.WithError(err).Warn("Failed to send patch cancelled output to server")
		}
	case stepErr != nil:
		if err := httpClient.SendPatchOutput(finalCtx, patchRunID, "failed", fullOutput.String(), stepErr.Error()); err != nil {
			logger.WithError(err).Warn("Failed to send patch failed output to server")
		}
	default:
		stage := "completed"
		if dryRun {
			stage = "dry_run_completed"
		}
		if err := httpClient.SendPatchOutput(finalCtx, patchRunID, stage, fullOutput.String(), ""); err != nil {
			logger.WithError(err).Warn("Failed to send patch output to server")
			return err
		}
	}

	if !dryRun {
		logger.Info("Sending post-upgrade report to refresh package lists...")
		if err := sendReport(false); err != nil {
			logger.WithError(err).Warn("Post-upgrade report failed")
		}
	}
	switch {
	case wasStopped:
		return errPatchRunStopped
	case stepErr != nil:
		return stepErr
	}
	return nil
}

// releaseUpgradeSteps does the work of runReleaseUpgrade. stopCtx ends when the
// user stops the run; runCtx only at the overall time limit.
func releaseUpgradeSteps(stopCtx, runCtx context.Context, run runCmd, note func(string), root, aptDir, target string, dryRun bool) error {
	from, err := releaseUpgradePreflight(stopCtx, run, note, root, target)
	if err != nil {
		return err
	}
	plan, err := debianrelease.PlanSources(aptDir, from, target)
	if err != nil {
		return err
	}
	noteThirdParty(note, plan.Summary)

	if dryRun {
		stage, err := os.MkdirTemp("", "patchmon-release-upgrade-")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(stage) }()
		if err := debianrelease.StageForSimulation(aptDir, stage, plan.During); err != nil {
			return err
		}
		opts := debianrelease.SimulationAptOptions(stage)
		note(fmt.Sprintf("Reading the %s package lists (the host's real sources are not changed)...", target))
		if _, err := run(stopCtx, "apt-get", append(opts, "update")...); err != nil {
			return fmt.Errorf("could not read the %s repositories: %w", target, err)
		}
		note(fmt.Sprintf("Simulating the upgrade to %s:", target))
		if _, err := run(stopCtx, "apt-get", append(opts, "-s", "full-upgrade")...); err != nil {
			return fmt.Errorf("the simulated upgrade failed: %w", err)
		}
		note("Simulation finished. Nothing on the host was changed.")
		return nil
	}

	note(fmt.Sprintf("Bringing %s fully up to date first.", from))
	if _, err := run(stopCtx, "apt-get", "update"); err != nil {
		return fmt.Errorf("apt-get update failed: %w", err)
	}
	if _, err := run(stopCtx, "apt-get", append(releaseUpgradeAptArgs, "full-upgrade")...); err != nil {
		return fmt.Errorf("updating %s failed: %w", from, err)
	}

	backup := filepath.Join(root, strings.TrimPrefix(releaseUpgradeBackupDir, "/"), fmt.Sprintf("apt-sources-%s-%s", from, time.Now().UTC().Format("20060102T150405Z")))
	if err := debianrelease.Backup(aptDir, backup, plan.Original); err != nil {
		return fmt.Errorf("could not back up the APT sources: %w", err)
	}
	note("Backed up the APT sources to " + backup)

	// From here the run is not stopped part way.
	if err := stopCtx.Err(); err != nil {
		return err
	}
	if err := debianrelease.Write(plan.During); err != nil {
		_ = debianrelease.Write(plan.Original)
		return fmt.Errorf("could not switch the APT sources: %w", err)
	}
	note(fmt.Sprintf("Switched the APT sources to %s.", target))

	if _, err := run(runCtx, "apt-get", "update"); err != nil {
		if rerr := debianrelease.Write(plan.Original); rerr != nil {
			return fmt.Errorf("could not read the %s repositories (%v), and restoring the APT sources failed: %w. Restore them from %s", target, err, rerr, backup)
		}
		note("Restored the original APT sources. Nothing was upgraded.")
		return fmt.Errorf("could not read the %s repositories, so nothing was upgraded: %w", target, err)
	}

	upgradeErr := func() error {
		if _, err := run(runCtx, "apt-get", append(releaseUpgradeAptArgs, "upgrade", "--without-new-pkgs")...); err != nil {
			return fmt.Errorf("the minimal upgrade step failed: %w", err)
		}
		if _, err := run(runCtx, "apt-get", append(releaseUpgradeAptArgs, "full-upgrade")...); err != nil {
			return fmt.Errorf("the full upgrade step failed: %w", err)
		}
		return nil
	}()

	if len(plan.Summary.ThirdParty) > 0 {
		if err := debianrelease.Write(plan.After); err != nil {
			note("Could not turn the third-party repositories back on: " + err.Error())
		} else {
			note("Turned the third-party repositories back on.")
			if _, err := run(runCtx, "apt-get", "update"); err != nil {
				note("apt-get update with the third-party repositories failed; check that they support " + target + ".")
			}
		}
	}
	if upgradeErr != nil {
		note(fmt.Sprintf("The host is part way to %s. Its APT sources stay on %s so it can be finished by hand: log in and run apt-get -f install, then apt-get full-upgrade. The original sources are in %s.", target, target, backup))
		return upgradeErr
	}
	note(fmt.Sprintf("Upgrade to Debian %s finished. The host reboots in one minute if it needs to.", target))
	return nil
}
