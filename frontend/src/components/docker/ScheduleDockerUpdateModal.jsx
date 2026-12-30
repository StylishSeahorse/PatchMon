import { useMutation, useQueryClient } from "@tanstack/react-query";
import { X } from "lucide-react";
import { useState } from "react";
import { useToast } from "../../contexts/ToastContext";
import { dockerAPI } from "../../utils/api";
import {
	dateInTimezone,
	dockerActionRequestError,
} from "../../utils/dockerActions";
import {
	buildRecurrenceCron,
	DEFAULT_RECURRENCE,
} from "../../utils/patchRecurrence";
import {
	MonthdayButtons,
	TimeButtons,
	WeekdayButtons,
} from "../patching/ScheduleButtons";
import ModalPortal from "../ui/ModalPortal";

const INPUT =
	"w-full rounded border border-secondary-300 dark:border-secondary-600 bg-white dark:bg-secondary-700 text-secondary-900 dark:text-white px-3 py-2";
const LABEL =
	"block text-sm font-medium text-secondary-700 dark:text-secondary-300 mb-1";

/** Schedules an update of the given containers, once or repeating. */
export default function ScheduleDockerUpdateModal({
	hostId,
	containers,
	timezone,
	onClose,
	onScheduled,
}) {
	const toast = useToast();
	const queryClient = useQueryClient();
	const [date, setDate] = useState(() => dateInTimezone(timezone, 1));
	const [recurrence, setRecurrence] = useState({
		...DEFAULT_RECURRENCE,
		time: "03:00",
	});
	const change = (values) => setRecurrence((r) => ({ ...r, ...values }));
	const once = recurrence.mode === "none";
	const cron = buildRecurrenceCron(recurrence);
	const ready = once ? Boolean(date) : Boolean(cron);

	const save = useMutation({
		mutationFn: () =>
			dockerAPI.createUpdateSchedule({
				host_id: hostId,
				container_ids: containers.map((c) => c.id),
				...(once
					? { run_at: `${date}T${recurrence.time}` }
					: { recurrence_cron: cron }),
			}),
		onSuccess: () => {
			toast.success(
				`Scheduled the update of ${containers.length} container${containers.length === 1 ? "" : "s"}`,
			);
			queryClient.invalidateQueries({
				queryKey: ["docker", "update-schedules"],
			});
			onScheduled?.();
			onClose();
		},
	});

	return (
		<ModalPortal>
			<div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
				<div
					role="dialog"
					aria-modal="true"
					aria-labelledby="schedule-docker-title"
					className="w-full max-w-lg max-h-[90vh] overflow-y-auto rounded-lg bg-white dark:bg-secondary-800 shadow-xl"
				>
					<div className="flex items-center justify-between px-5 py-4 border-b border-secondary-200 dark:border-secondary-600">
						<h3
							id="schedule-docker-title"
							className="text-lg font-medium text-secondary-900 dark:text-white"
						>
							Schedule container updates
						</h3>
						<button
							type="button"
							onClick={onClose}
							aria-label="Close"
							className="text-secondary-400 hover:text-secondary-600 dark:hover:text-secondary-200"
						>
							<X className="h-5 w-5" />
						</button>
					</div>
					<form
						onSubmit={(e) => {
							e.preventDefault();
							save.mutate();
						}}
						className="px-5 py-4 space-y-4"
					>
						<p className="text-sm text-secondary-700 dark:text-secondary-300 max-h-24 overflow-y-auto">
							{containers.map((c) => c.name).join(", ")}
						</p>
						<div>
							<label htmlFor="docker-schedule-repeat" className={LABEL}>
								Repeat
							</label>
							<select
								id="docker-schedule-repeat"
								value={recurrence.mode}
								onChange={(e) => change({ mode: e.target.value })}
								className={INPUT}
							>
								<option value="none">Once</option>
								<option value="daily">Every day</option>
								<option value="weekly">Every week</option>
								<option value="monthly">Every month</option>
							</select>
						</div>
						{once && (
							<div>
								<label htmlFor="docker-schedule-date" className={LABEL}>
									Date
								</label>
								<input
									id="docker-schedule-date"
									type="date"
									required
									min={dateInTimezone(timezone)}
									value={date}
									onChange={(e) => setDate(e.target.value)}
									className={INPUT}
								/>
							</div>
						)}
						{recurrence.mode === "weekly" && (
							<WeekdayButtons
								value={recurrence.weekdays}
								onChange={(weekdays) => change({ weekdays })}
							/>
						)}
						{recurrence.mode === "monthly" && (
							<MonthdayButtons
								value={recurrence.monthday}
								onChange={(monthday) => change({ monthday })}
							/>
						)}
						<TimeButtons
							value={recurrence.time}
							onChange={(time) => change({ time })}
						/>
						<p className="text-xs text-secondary-500 dark:text-secondary-400">
							Time in the organization timezone ({timezone}). Each container is
							only recreated, and briefly down, when its image has changed.
						</p>
						{save.isError && (
							<p
								role="alert"
								className="text-sm text-red-600 dark:text-red-400"
							>
								{dockerActionRequestError(save.error)}
							</p>
						)}
						<div className="flex justify-end gap-2 pt-2">
							<button type="button" onClick={onClose} className="btn-outline">
								Close
							</button>
							<button
								type="submit"
								disabled={!ready || save.isPending}
								className="btn-primary disabled:opacity-50"
							>
								{save.isPending ? "Scheduling…" : "Schedule"}
							</button>
						</div>
					</form>
				</div>
			</div>
		</ModalPortal>
	);
}
