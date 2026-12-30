import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, History } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { dockerAPI, formatRelativeTime } from "../../utils/api";
import {
	DOCKER_ACTION_LABELS,
	dockerActionStarter,
	dockerActionStatusMeta,
	isDockerActionActive,
} from "../../utils/dockerActions";

const INVENTORY_REFRESH_MS = 8000;

/** Recent container updates and image pulls, optionally for one host. */
export default function DockerActionsList({ hostId, limit = 10 }) {
	const [open, setOpen] = useState(null);
	const { data, isLoading } = useQuery({
		queryKey: ["docker", "actions", hostId ?? "all", limit],
		queryFn: () =>
			dockerAPI
				.listActions({ host_id: hostId, limit })
				.then((res) => res.data.actions || []),
		refetchInterval: (query) =>
			(query.state.data || []).some((a) => isDockerActionActive(a.status))
				? 3000
				: 30000,
	});
	const actions = data || [];

	// When an update finishes, the agent sends a fresh inventory a few seconds
	// later. Reload what the page shows about its containers and images then.
	const queryClient = useQueryClient();
	const activeCount = actions.filter((a) =>
		isDockerActionActive(a.status),
	).length;
	const previousActive = useRef(0);
	useEffect(() => {
		const finished = activeCount < previousActive.current;
		previousActive.current = activeCount;
		if (!finished) return;
		setTimeout(
			() => queryClient.invalidateQueries({ queryKey: ["docker"] }),
			INVENTORY_REFRESH_MS,
		);
	}, [activeCount, queryClient]);

	return (
		<div className="card">
			<div className="px-4 py-3 border-b border-secondary-200 dark:border-secondary-600 flex items-center gap-2">
				<History className="h-4 w-4 text-secondary-500" aria-hidden />
				<h3 className="text-sm font-medium text-secondary-900 dark:text-white">
					Recent updates
				</h3>
			</div>
			{isLoading ? (
				<p className="px-4 py-3 text-sm text-secondary-500">Loading…</p>
			) : actions.length === 0 ? (
				<p className="px-4 py-3 text-sm text-secondary-500 dark:text-secondary-400">
					No container updates or image pulls yet.
				</p>
			) : (
				<ul className="divide-y divide-secondary-200 dark:divide-secondary-600">
					{actions.map((a) => {
						const meta = dockerActionStatusMeta(a.status);
						const expanded = open === a.id;
						const starter = dockerActionStarter(a);
						return (
							<li key={a.id} className="px-4 py-2 text-sm">
								<button
									type="button"
									onClick={() => setOpen(expanded ? null : a.id)}
									className="w-full flex flex-wrap items-center gap-x-3 gap-y-1 text-left"
									aria-expanded={expanded}
								>
									{expanded ? (
										<ChevronDown className="h-4 w-4 text-secondary-400" />
									) : (
										<ChevronRight className="h-4 w-4 text-secondary-400" />
									)}
									<span className={`${meta.className} w-fit`}>
										{meta.label}
									</span>
									<span className="font-medium text-secondary-900 dark:text-white">
										{a.target_name}
									</span>
									<span className="text-secondary-500 dark:text-secondary-400">
										{DOCKER_ACTION_LABELS[a.action] || a.action}
										{!hostId && a.host_name ? ` on ${a.host_name}` : ""}
									</span>
									<span className="ml-auto text-xs text-secondary-500 dark:text-secondary-400">
										{formatRelativeTime(a.created_at)}
										{starter ? ` by ${starter}` : ""}
									</span>
								</button>
								{a.message && (
									<p className="mt-1 ml-7 text-secondary-600 dark:text-secondary-300">
										{a.message}
									</p>
								)}
								{expanded && (
									<pre className="mt-2 ml-7 max-h-64 overflow-auto rounded bg-secondary-900 text-secondary-100 text-xs p-3 whitespace-pre-wrap">
										{a.output || "No output yet."}
									</pre>
								)}
							</li>
						);
					})}
				</ul>
			)}
		</div>
	);
}
