import { describe, expect, it, vi } from "vitest";
import {
	DOCKER_ACTION_TIMEOUT_MESSAGE,
	waitForDockerAction,
} from "../../utils/dockerActions";

const reply = (status, extra = {}) => ({
	data: { action: { id: "a1", status, ...extra } },
});

describe("waitForDockerAction", () => {
	it("polls until the action leaves pending", async () => {
		const getAction = vi
			.fn()
			.mockResolvedValueOnce(reply("pending"))
			.mockResolvedValueOnce(reply("pending"))
			.mockResolvedValueOnce(
				reply("failed", { error_message: "container is running" }),
			);
		const action = await waitForDockerAction("a1", { getAction, interval: 1 });
		expect(getAction).toHaveBeenCalledTimes(3);
		expect(getAction).toHaveBeenCalledWith("a1");
		expect(action.status).toBe("failed");
		expect(action.error_message).toBe("container is running");
	});

	it("gives up after the timeout", async () => {
		let t = 0;
		const getAction = vi.fn(async () => {
			t += 100;
			return reply("pending");
		});
		await expect(
			waitForDockerAction("a1", {
				getAction,
				interval: 1,
				timeout: 250,
				now: () => t,
			}),
		).rejects.toThrow(DOCKER_ACTION_TIMEOUT_MESSAGE);
		expect(getAction).toHaveBeenCalledTimes(3);
	});

	it("stops when aborted", async () => {
		const controller = new AbortController();
		const getAction = vi.fn(async () => reply("pending"));
		const done = waitForDockerAction("a1", {
			getAction,
			interval: 50,
			signal: controller.signal,
		});
		controller.abort();
		await expect(done).rejects.toMatchObject({ name: "AbortError" });
		expect(getAction).not.toHaveBeenCalled();
	});

	it("propagates request errors", async () => {
		const getAction = vi.fn().mockRejectedValue(new Error("Network Error"));
		await expect(
			waitForDockerAction("a1", { getAction, interval: 1 }),
		).rejects.toThrow("Network Error");
	});
});
