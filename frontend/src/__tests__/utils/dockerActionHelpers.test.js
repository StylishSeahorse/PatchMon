import { describe, expect, it } from "vitest";
import { dateInTimezone, dockerActionStarter } from "../../utils/dockerActions";
import { runPath } from "../../utils/patchRun";

describe("docker action helpers", () => {
	it("names who or what started an action", () => {
		expect(dockerActionStarter({ requested_by: "sam" })).toBe("sam");
		expect(dockerActionStarter({ requested_by: "sam", scheduled: true })).toBe(
			"sam's schedule",
		);
		expect(dockerActionStarter({ policy_name: "Nightly" })).toBe(
			"policy Nightly",
		);
		expect(dockerActionStarter({})).toBe("");
	});

	it("takes the date from the organization timezone", () => {
		const now = new Date("2026-12-31T20:00:00Z");
		expect(dateInTimezone("Asia/Tokyo", 0, now)).toBe("2027-01-01");
		expect(dateInTimezone("America/New_York", 1, now)).toBe("2027-01-01");
	});

	it("links Docker runs to their own page", () => {
		expect(runPath({ id: "1", patch_type: "docker" })).toBe(
			"/docker/actions/1",
		);
		expect(runPath({ id: "1", patch_type: "patch_all" })).toBe(
			"/patching/runs/1",
		);
	});
});
