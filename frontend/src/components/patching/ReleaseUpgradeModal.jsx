import { AlertTriangle, ArrowUpCircle, X } from "lucide-react";
import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useToast } from "../../contexts/ToastContext";
import { RELEASE_UPGRADE, releaseLabel } from "../../utils/debianRelease";
import { patchingAPI } from "../../utils/patchingApi";
import ModalPortal from "../ui/ModalPortal";

/**
 * Starts a Debian release upgrade: the agent checks the host and simulates
 * the upgrade, then the run waits on its detail page for approval.
 */
export default function ReleaseUpgradeModal({ host, release, onClose }) {
	const navigate = useNavigate();
	const toast = useToast();
	const [backedUp, setBackedUp] = useState(false);
	const [starting, setStarting] = useState(false);
	const target = releaseLabel(release.next.version, release.next.codename);
	const hostName = host.friendly_name || host.hostname;

	const start = async () => {
		setStarting(true);
		try {
			const res = await patchingAPI.trigger(
				host.id,
				RELEASE_UPGRADE,
				null,
				null,
				{ dry_run: true, target_release: release.next.codename },
			);
			toast.success(
				`Checking ${hostName} and simulating the upgrade. Approve it from the run once the dry run passes.`,
			);
			onClose();
			if (res?.patch_run_id) navigate(`/patching/runs/${res.patch_run_id}`);
		} catch (err) {
			toast.error(
				err?.response?.data?.error || err?.message || "Could not start",
			);
		} finally {
			setStarting(false);
		}
	};

	return (
		<ModalPortal>
			<div className="fixed inset-0 z-[120] flex items-center justify-center p-4 bg-black/50">
				<div
					role="dialog"
					aria-modal="true"
					aria-labelledby="release-upgrade-title"
					className="bg-white dark:bg-secondary-800 rounded-lg shadow-xl max-w-lg w-full max-h-[90vh] overflow-y-auto"
				>
					<div className="flex items-center justify-between p-4 border-b border-secondary-200 dark:border-secondary-600">
						<h3
							id="release-upgrade-title"
							className="text-lg font-semibold text-secondary-900 dark:text-white flex items-center gap-2"
						>
							<ArrowUpCircle className="h-5 w-5 text-primary-600" />
							Upgrade to {target}
						</h3>
						<button
							type="button"
							onClick={onClose}
							className="text-secondary-400 hover:text-secondary-600"
							aria-label="Close"
						>
							<X className="h-5 w-5" />
						</button>
					</div>
					<div className="p-4 space-y-4 text-sm text-secondary-700 dark:text-secondary-300">
						<p>
							<span className="font-medium text-secondary-900 dark:text-white">
								{hostName}
							</span>{" "}
							runs {releaseLabel(release.version, release.codename)}.
						</p>
						<div className="flex gap-3 rounded border border-warning-300 bg-warning-50 dark:border-warning-700 dark:bg-warning-900/20 p-3">
							<AlertTriangle className="h-5 w-5 flex-shrink-0 text-warning-600" />
							<p>
								A release upgrade cannot be undone. If it fails part way, the
								host needs fixing by hand. Take a snapshot or backup of the host
								first.
							</p>
						</div>
						<div>
							<p className="font-medium text-secondary-900 dark:text-white mb-1">
								What happens
							</p>
							<ol className="list-decimal ml-5 space-y-1">
								<li>
									The agent checks the host (plain Debian, no broken or held
									packages, enough disk space) and simulates the upgrade against
									the {release.next.codename} repositories. Nothing on the host
									changes.
								</li>
								<li>You review the result and approve the run.</li>
								<li>
									The agent brings {release.codename} up to date, backs up the
									APT sources, switches Debian's repositories to{" "}
									{release.next.codename} and runs the upgrade, keeping your
									existing configuration files.
								</li>
								<li>
									Third-party repositories (Docker, NodeSource and so on) are
									turned off during the upgrade and back on afterwards. Update
									them for {release.next.codename} yourself.
								</li>
								<li>The host reboots one minute after the upgrade succeeds.</li>
							</ol>
						</div>
						<label className="flex items-start gap-2">
							<input
								type="checkbox"
								checked={backedUp}
								onChange={(e) => setBackedUp(e.target.checked)}
								className="mt-0.5"
							/>
							<span>I have a snapshot or backup of this host.</span>
						</label>
					</div>
					<div className="flex justify-end gap-2 p-4 border-t border-secondary-200 dark:border-secondary-600">
						<button type="button" onClick={onClose} className="btn-outline">
							Cancel
						</button>
						<button
							type="button"
							onClick={start}
							disabled={!backedUp || starting}
							className="btn-primary disabled:opacity-60"
						>
							{starting ? "Starting…" : "Run checks and dry run"}
						</button>
					</div>
				</div>
			</div>
		</ModalPortal>
	);
}
