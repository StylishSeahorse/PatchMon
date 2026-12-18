import { describe, expect, it } from "vitest";
import { parseDebianRelease, releaseLabel } from "../../utils/debianRelease";

describe("parseDebianRelease", () => {
	it("reads the release and the one it upgrades to", () => {
		expect(parseDebianRelease("Debian GNU/Linux", "12 (bookworm)")).toEqual({
			version: 12,
			codename: "bookworm",
			next: { version: 13, codename: "trixie" },
		});
		expect(
			parseDebianRelease("Debian GNU/Linux", "11 (bullseye)").next,
		).toEqual({ version: 12, codename: "bookworm" });
		expect(parseDebianRelease("Debian GNU/Linux", "12").codename).toBe(
			"bookworm",
		);
	});

	it("offers nothing past the newest supported release", () => {
		expect(
			parseDebianRelease("Debian GNU/Linux", "13 (trixie)").next,
		).toBeNull();
		expect(
			parseDebianRelease("Debian GNU/Linux", "9 (stretch)").next,
		).toBeNull();
	});

	it("ignores other systems and unknown versions", () => {
		expect(parseDebianRelease("Ubuntu", "24.04 LTS (Noble Numbat)")).toBeNull();
		expect(parseDebianRelease("Debian GNU/Linux", "trixie/sid")).toBeNull();
		expect(parseDebianRelease(null, null)).toBeNull();
	});

	it("labels a release", () => {
		expect(releaseLabel(13, "trixie")).toBe("Debian 13 (trixie)");
		expect(releaseLabel(9, "")).toBe("Debian 9");
	});
});
