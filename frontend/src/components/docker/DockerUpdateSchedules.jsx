import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CalendarClock, X } from "lucide-react";
import { useAuth } from "../../contexts/AuthContext";
import { useToast } from "../../contexts/ToastContext";
import { dockerAPI, formatDate } from "../../utils/api";
import { dockerActionRequestError } from "../../utils/dockerActions";
import { describeRecurrence } from "../../utils/patchRecurrence";

const NAMES_SHOWN = 4;

/** Container updates scheduled on a host. Renders nothing when there are none. */
export default function DockerUpdateSchedules({ hostId }) {
	const { canManageDocker } = useAuth();
	const toast = useToast();
	const queryClient = useQueryClient();
	const { data } = useQuery({
		queryKey: ["docker", "update-schedules", hostId],
		queryFn: () =>
			dockerAPI
				.listUpdateSchedules({ host_id: hostId })
				.then((res) => res.data),
		refetchInterval: 60000,
	});
	const cancel = useMutation({
		mutationFn: (id) => dockerAPI.deleteUpdateSchedule(id),
		onSuccess: () => toast.success("Scheduled update cancelled"),
		onError: (err) => toast.error(dockerActionRequestError(err)),
		onSettled: () =>
			queryClient.invalidateQueries({
				queryKey: ["docker", "update-schedules"],
			}),
	});
	const schedules = data?.schedules || [];
	if (schedules.length === 0) return null;

	return (
		<div className="card">
			<div className="px-4 py-3 border-b border-secondary-200 dark:border-secondary-600 flex items-center gap-2">
				<CalendarClock className="h-4 w-4 text-secondary-500" aria-hidden />
				<h3 className="text-sm font-medium text-secondary-900 dark:text-white">
					Scheduled updates
				</h3>
			</div>
			<ul className="divide-y divide-secondary-200 dark:divide-secondary-600">
				{schedules.map((s) => {
					const more = s.container_names.length - NAMES_SHOWN;
					return (
						<li
							key={s.id}
							className="px-4 py-2 text-sm flex items-center gap-3"
						>
							<div className="min-w-0 flex-1">
								<p
									className="font-medium text-secondary-900 dark:text-white truncate"
									title={s.container_names.join(", ")}
								>
									{s.container_names.slice(0, NAMES_SHOWN).join(", ")}
									{more > 0 ? ` and ${more} more` : ""}
								</p>
								<p className="text-xs text-secondary-500 dark:text-secondary-400">
									{s.recurrence_cron
										? `${describeRecurrence(s.recurrence_cron, data.timezone)}. Next: ${formatDate(s.next_run_at)}`
										: `Once, ${formatDate(s.next_run_at)}`}
									{s.created_by ? `, set by ${s.created_by}` : ""}
								</p>
							</div>
							{canManageDocker() && (
								<button
									type="button"
									onClick={() => cancel.mutate(s.id)}
									disabled={cancel.isPending}
									className="inline-flex items-center gap-1 text-xs text-red-600 dark:text-red-400 hover:underline disabled:opacity-50"
									aria-label={`Cancel the scheduled update of ${s.container_names.join(", ")}`}
								>
									<X className="h-3.5 w-3.5" aria-hidden />
									Cancel
								</button>
							)}
						</li>
					);
				})}
			</ul>
		</div>
	);
}
