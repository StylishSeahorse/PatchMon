import { CalendarClock, RefreshCw } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router-dom";
import { useAuth } from "../../contexts/AuthContext";
import { useSettings } from "../../contexts/SettingsContext";
import { useUpdateContainers } from "../../hooks/useUpdateContainers";
import { dockerAPI } from "../../utils/api";
import { containersWithUpdates } from "../../utils/dockerActions";
import DockerActionButton from "./DockerActionButton";
import DockerActionsList from "./DockerActionsList";
import DockerUpdateSchedules from "./DockerUpdateSchedules";
import ScheduleDockerUpdateModal from "./ScheduleDockerUpdateModal";
import UpdateStatusBadge from "./UpdateStatusBadge";

const TOOL =
	"inline-flex items-center gap-1.5 px-2 py-1.5 text-xs font-medium rounded border transition-colors disabled:opacity-50 disabled:cursor-not-allowed";
const TOOL_OUTLINE = `${TOOL} text-primary-600 dark:text-primary-400 bg-primary-50 dark:bg-primary-900/20 hover:bg-primary-100 dark:hover:bg-primary-900/30 border-primary-200 dark:border-primary-800`;
const TOOL_PRIMARY = `${TOOL} text-white bg-primary-600 hover:bg-primary-700 border-primary-600`;

function SelectBox({ checked, onChange, label }) {
	return (
		<input
			type="checkbox"
			checked={checked}
			onChange={onChange}
			aria-label={label}
			title={label}
			className="h-4 w-4 rounded border-secondary-300 dark:border-secondary-600 text-primary-600 focus:ring-primary-500"
		/>
	);
}

/**
 * A host's containers on its Docker tab. Users who can manage Docker can
 * select containers and update them now or on a schedule.
 */
export default function HostContainersTable({ hostId, containers }) {
	const { canManageDocker } = useAuth();
	const { settings } = useSettings();
	const canManage = canManageDocker();
	const timezone = settings?.timezone || "UTC";
	// Names, because updating a container gives it a new ID.
	const [selectedNames, setSelectedNames] = useState(() => new Set());
	const [scheduling, setScheduling] = useState(false);
	const update = useUpdateContainers();

	const selected = containers.filter((c) => selectedNames.has(c.name));
	const outdated = containersWithUpdates(containers);
	const allSelected =
		containers.length > 0 && selected.length === containers.length;
	const select = (list) => setSelectedNames(new Set(list.map((c) => c.name)));
	const toggle = (name) =>
		setSelectedNames((prev) => {
			const next = new Set(prev);
			if (!next.delete(name)) next.add(name);
			return next;
		});

	if (containers.length === 0) {
		return (
			<p className="text-secondary-500 dark:text-white text-center py-4">
				No containers found
			</p>
		);
	}

	return (
		<div className="space-y-4">
			{canManage && (
				<div className="flex flex-wrap items-center gap-2">
					<span className="text-sm text-secondary-600 dark:text-secondary-300 mr-1">
						{selected.length > 0
							? `${selected.length} selected`
							: "Select containers to update"}
					</span>
					<button
						type="button"
						onClick={() =>
							update.mutate(selected, { onSuccess: () => select([]) })
						}
						disabled={selected.length === 0 || update.isPending}
						className={TOOL_PRIMARY}
						title="Pull each selected container's image and recreate it if the image changed"
					>
						<RefreshCw
							className={`h-3.5 w-3.5 ${update.isPending ? "animate-spin" : ""}`}
						/>
						Update now
					</button>
					<button
						type="button"
						onClick={() => setScheduling(true)}
						disabled={selected.length === 0}
						className={TOOL_OUTLINE}
					>
						<CalendarClock className="h-3.5 w-3.5" />
						Schedule
					</button>
					{outdated.length > 0 && (
						<button
							type="button"
							onClick={() => select(outdated)}
							className={TOOL_OUTLINE}
						>
							Select all with updates ({outdated.length})
						</button>
					)}
					{selected.length > 0 && (
						<button
							type="button"
							onClick={() => select([])}
							className="text-xs text-secondary-500 hover:text-secondary-700 dark:text-secondary-300 dark:hover:text-white px-2"
						>
							Clear
						</button>
					)}
				</div>
			)}

			<div className="overflow-x-auto">
				<table className="w-full text-sm">
					<thead>
						<tr className="text-left text-xs text-secondary-500 dark:text-white border-b border-secondary-200 dark:border-secondary-600">
							{canManage && (
								<th className="pb-2 w-8">
									<SelectBox
										checked={allSelected}
										onChange={() => select(allSelected ? [] : containers)}
										label="Select all containers"
									/>
								</th>
							)}
							<th className="pb-2 font-medium">Status</th>
							<th className="pb-2 font-medium">Name</th>
							<th className="pb-2 font-medium">Image</th>
							<th className="pb-2 font-medium">Ports</th>
							<th className="pb-2 font-medium">Updates</th>
							<th className="pb-2 font-medium text-right">Uptime</th>
							{canManage && (
								<th className="pb-2 font-medium text-right">Update</th>
							)}
						</tr>
					</thead>
					<tbody className="divide-y divide-secondary-100 dark:divide-secondary-700">
						{containers.map((container) => (
							<tr
								key={container.id}
								className={
									selectedNames.has(container.name) && canManage
										? "bg-primary-50 dark:bg-primary-600/20"
										: "hover:bg-secondary-50 dark:hover:bg-secondary-700/50"
								}
							>
								{canManage && (
									<td className="py-2 w-8">
										<SelectBox
											checked={selectedNames.has(container.name)}
											onChange={() => toggle(container.name)}
											label={`Select ${container.name}`}
										/>
									</td>
								)}
								<td className="py-2">
									<span
										className={`inline-flex items-center gap-1.5 px-2 py-0.5 rounded text-xs font-medium ${
											container.state === "running"
												? "bg-green-100 dark:bg-green-900/30 text-green-700 dark:text-green-400"
												: container.state === "exited"
													? "bg-red-100 dark:bg-red-900/30 text-red-700 dark:text-red-400"
													: "bg-yellow-100 dark:bg-yellow-900/30 text-yellow-700 dark:text-yellow-400"
										}`}
									>
										<span
											className={`w-1.5 h-1.5 rounded-full ${
												container.state === "running"
													? "bg-green-500"
													: container.state === "exited"
														? "bg-red-500"
														: "bg-yellow-500"
											}`}
										/>
										{container.state}
									</span>
								</td>
								<td className="py-2 font-medium">
									<Link
										to={`/docker/containers/${container.id}`}
										className="text-primary-600 dark:text-primary-400 hover:text-primary-900 dark:hover:text-primary-300"
									>
										{container.name}
									</Link>
								</td>
								<td
									className="py-2 font-mono text-xs text-secondary-600 dark:text-white max-w-[200px] truncate"
									title={container.image}
								>
									{container.image}
								</td>
								<td className="py-2 text-xs text-secondary-500 dark:text-white">
									{container.ports &&
									Object.keys(container.ports).length > 0 ? (
										<div className="flex flex-wrap gap-1">
											{Object.entries(container.ports)
												.slice(0, 3)
												.map(([portKey, portValue]) => {
													// portKey is like "80/tcp" (private port), portValue is like "0.0.0.0:8080" (public binding)
													// Format: "0.0.0.0:8080->80/tcp" or just "80/tcp" if no public port
													const portStr = portValue
														? `${portValue}->${portKey}`
														: portKey;
													return (
														<span
															key={portKey}
															className="px-1.5 py-0.5 bg-blue-100 dark:bg-blue-900/30 text-blue-700 dark:text-blue-400 rounded text-xs font-mono"
															title={portStr}
														>
															{portStr}
														</span>
													);
												})}
											{Object.keys(container.ports).length > 3 && (
												<span className="text-secondary-400">
													+{Object.keys(container.ports).length - 3}
												</span>
											)}
										</div>
									) : (
										<span className="text-secondary-400">-</span>
									)}
								</td>
								<td className="py-2">
									<UpdateStatusBadge status={container.update_status} />
								</td>
								<td className="py-2 text-xs text-secondary-500 dark:text-white text-right">
									{container.status || "-"}
								</td>
								{canManage && (
									<td className="py-2 text-right">
										<DockerActionButton
											start={() => dockerAPI.updateContainer(container.id)}
											label="Update"
											busyLabel={`Updating ${container.name}…`}
											title={`Update ${container.name}`}
											compact
										/>
									</td>
								)}
							</tr>
						))}
					</tbody>
				</table>
			</div>

			<DockerUpdateSchedules hostId={hostId} />
			<DockerActionsList hostId={hostId} />

			{scheduling && selected.length > 0 && (
				<ScheduleDockerUpdateModal
					hostId={hostId}
					containers={selected}
					timezone={timezone}
					onClose={() => setScheduling(false)}
					onScheduled={() => select([])}
				/>
			)}
		</div>
	);
}
