// Polling for the result of a Docker action the agent carries out, such as
// removing a container from its host.

export const DOCKER_ACTION_POLL_INTERVAL_MS = 1500;
// A little longer than the server's own three-minute limit, after which the
// server reports the action as failed.
export const DOCKER_ACTION_POLL_TIMEOUT_MS = 200_000;

export const DOCKER_ACTION_TIMEOUT_MESSAGE =
	"No result from the agent yet. Refresh the page later to see whether the resource was removed.";

const sleep = (ms, signal) =>
	new Promise((resolve, reject) => {
		if (signal?.aborted) {
			reject(new DOMException("Aborted", "AbortError"));
			return;
		}
		const timer = setTimeout(resolve, ms);
		signal?.addEventListener(
			"abort",
			() => {
				clearTimeout(timer);
				reject(new DOMException("Aborted", "AbortError"));
			},
			{ once: true },
		);
	});

// waitForDockerAction polls getAction(id) until the action is no longer
// pending and returns it. It throws on timeout or when signal aborts.
export async function waitForDockerAction(
	actionId,
	{
		getAction,
		interval = DOCKER_ACTION_POLL_INTERVAL_MS,
		timeout = DOCKER_ACTION_POLL_TIMEOUT_MS,
		signal,
		now = () => Date.now(),
	},
) {
	const deadline = now() + timeout;
	for (;;) {
		await sleep(interval, signal);
		const response = await getAction(actionId);
		const action = response?.data?.action;
		if (action && action.status !== "pending") {
			return action;
		}
		if (now() >= deadline) {
			throw new Error(DOCKER_ACTION_TIMEOUT_MESSAGE);
		}
	}
}
