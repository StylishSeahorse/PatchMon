import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useToast } from "../contexts/ToastContext";
import { dockerAPI } from "../utils/api";
import { dockerActionRequestError } from "../utils/dockerActions";

/**
 * Queues an update for each of a list of containers. Each is its own action;
 * the agent runs them one at a time and Recent updates shows their progress.
 */
export function useUpdateContainers() {
	const toast = useToast();
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: (containers) =>
			Promise.allSettled(
				containers.map((c) => dockerAPI.updateContainer(c.id)),
			),
		onSuccess: (results) => {
			const failed = results.filter((r) => r.status === "rejected");
			const queued = results.length - failed.length;
			if (queued > 0) {
				toast.success(
					`Queued ${queued} container update${queued === 1 ? "" : "s"}. Progress shows under Recent updates.`,
				);
			}
			if (failed.length > 0) {
				toast.error(
					`${failed.length} could not be queued: ${dockerActionRequestError(failed[0].reason)}`,
				);
			}
			queryClient.invalidateQueries({ queryKey: ["docker", "actions"] });
		},
	});
}
