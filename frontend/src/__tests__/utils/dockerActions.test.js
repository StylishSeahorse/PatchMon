import { describe, expect, it } from "vitest";
import {
	containersWithUpdates,
	dockerActionRequestError,
	dockerActionStatusMeta,
	isDockerActionActive,
} from "../../utils/dockerActions";

describe("dockerActions", () => {
	it("treats queued and running as active", () => {
		expect(isDockerActionActive("queued")).toBe(true);
		expect(isDockerActionActive("running")).toBe(true);
		expect(isDockerActionActive("completed")).toBe(false);
		expect(isDockerActionActive("failed")).toBe(false);
	});

	it("labels statuses, with a fallback for unknown ones", () => {
		expect(dockerActionStatusMeta("failed").label).toBe("Failed");
		expect(dockerActionStatusMeta("weird").label).toBe("weird");
	});

	it("offers updates only for containers with an update or a pending recreate", () => {
		const list = [
			{ name: "a", update_status: "update_available" },
			{ name: "b", update_status: "recreate_needed" },
			{ name: "c", update_status: "up_to_date" },
			{ name: "d" },
		];
		expect(containersWithUpdates(list).map((c) => c.name)).toEqual(["a", "b"]);
		expect(containersWithUpdates()).toEqual([]);
	});

	it("prefers the server's error message", () => {
		expect(
			dockerActionRequestError({ response: { data: { error: "busy" } } }),
		).toBe("busy");
		expect(dockerActionRequestError(new Error("Network Error"))).toBe(
			"Network Error",
		);
	});
});
