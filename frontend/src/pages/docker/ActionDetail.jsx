import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, RefreshCw } from "lucide-react";
import { Link, useParams } from "react-router-dom";
import { dockerAPI, formatDate } from "../../utils/api";
import {
	DOCKER_ACTION_LABELS,
	dockerActionStarter,
	dockerActionStatusMeta,
	isDockerActionActive,
} from "../../utils/dockerActions";

/** One container update or image pull: its result and log. */
const ActionDetail = () => {
	const { id } = useParams();
	const {
		data: action,
		isLoading,
		error,
	} = useQuery({
		queryKey: ["docker", "action", id],
		queryFn: () => dockerAPI.getAction(id).then((res) => res.data),
		refetchInterval: (query) =>
			isDockerActionActive(query.state.data?.status) ? 2000 : false,
	});

	const back = (
		<Link
			to="/patching?tab=runs"
			className="inline-flex items-center text-sm text-primary-600 hover:text-primary-900 dark:text-primary-400 dark:hover:text-primary-300"
		>
			<ArrowLeft className="h-4 w-4 mr-2" />
			Back to Runs & History
		</Link>
	);

	if (isLoading) {
		return (
			<div className="flex items-center justify-center h-64">
				<RefreshCw className="h-8 w-8 animate-spin text-secondary-400" />
			</div>
		);
	}
	if (error || !action) {
		return (
			<div className="space-y-4">
				{back}
				<div className="card p-4 text-sm text-red-600 dark:text-red-400">
					{error?.response?.status === 404 || !error
						? "This Docker update was not found."
						: "Failed to load this Docker update."}
				</div>
			</div>
		);
	}

	const meta = dockerActionStatusMeta(action.status);
	const facts = [
		[
			"Host",
			<Link
				key="host"
				to={`/hosts/${action.host_id}`}
				className="text-primary-600 dark:text-primary-400 hover:underline"
			>
				{action.host_name || action.host_id}
			</Link>,
		],
		["Started by", dockerActionStarter(action) || "—"],
		["Requested", formatDate(action.created_at)],
		["Started", action.started_at ? formatDate(action.started_at) : "—"],
		["Finished", action.completed_at ? formatDate(action.completed_at) : "—"],
	];

	return (
		<div className="space-y-6">
			{back}
			<div className="flex flex-wrap items-center gap-3">
				<h1 className="text-2xl font-semibold text-secondary-900 dark:text-white [overflow-wrap:anywhere]">
					{DOCKER_ACTION_LABELS[action.action] || action.action}:{" "}
					{action.target_name}
				</h1>
				<span className={`${meta.className} w-fit`}>{meta.label}</span>
			</div>
			{action.message && (
				<div
					className={`card p-4 text-sm [overflow-wrap:anywhere] ${
						action.status === "failed"
							? "text-red-700 dark:text-red-300"
							: "text-secondary-900 dark:text-white"
					}`}
				>
					{action.message}
				</div>
			)}
			<dl className="card p-4 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-4 text-sm">
				{facts.map(([label, value]) => (
					<div key={label}>
						<dt className="text-secondary-500 dark:text-secondary-400">
							{label}
						</dt>
						<dd className="mt-1 text-secondary-900 dark:text-white">{value}</dd>
					</div>
				))}
			</dl>
			<div className="card p-4">
				<h2 className="text-sm font-medium text-secondary-900 dark:text-white mb-2">
					Log
				</h2>
				<pre className="max-h-[60vh] overflow-auto rounded bg-secondary-900 text-secondary-100 text-xs p-3 whitespace-pre-wrap">
					{action.output || "No output."}
				</pre>
			</div>
		</div>
	);
};

export default ActionDetail;
