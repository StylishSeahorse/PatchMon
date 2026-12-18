// Debian releases PatchMon can upgrade between, oldest first. Debian upgrades
// one release at a time. The server and the agent check this again.
const DEBIAN_RELEASES = [
	{ version: 10, codename: "buster" },
	{ version: 11, codename: "bullseye" },
	{ version: 12, codename: "bookworm" },
	{ version: 13, codename: "trixie" },
];

export const RELEASE_UPGRADE = "release_upgrade";

/**
 * A host's Debian release from its reported OS ("Debian GNU/Linux",
 * "12 (bookworm)"), with the release it can upgrade to. null for anything
 * but Debian.
 */
export function parseDebianRelease(osType, osVersion) {
	if (!(osType || "").trim().toLowerCase().startsWith("debian")) return null;
	const m = /^(\d+)(?:\.\d+)*\s*(?:\(([a-z]+)\))?/.exec(
		(osVersion || "").trim(),
	);
	if (!m) return null;
	const version = Number(m[1]);
	const i = DEBIAN_RELEASES.findIndex((r) => r.version === version);
	const known = i >= 0 ? DEBIAN_RELEASES[i] : null;
	const next = i >= 0 ? DEBIAN_RELEASES[i + 1] : null;
	return {
		version,
		codename: m[2] || known?.codename || "",
		next: next ? { version: next.version, codename: next.codename } : null,
	};
}

/** "Debian 12 (bookworm)" */
export function releaseLabel(version, codename) {
	return codename ? `Debian ${version} (${codename})` : `Debian ${version}`;
}
