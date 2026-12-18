import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Download, RefreshCw } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useToast } from "../../contexts/ToastContext";
import { dockerAPI } from "../../utils/api";
import {
	dockerActionRequestError,
	isDockerActionActive,
} from "../../utils/dockerActions";

const POLL_MS = 2000;
// The agent sends a fresh inventory just after it reports, so look again then.
const INVENTORY_REFRESH_MS = 8000;

const ICONS = { update: RefreshCw, pull: Download };

/**
 * Starts a Docker action on the agent and follows it to the end.
 * `start` returns the API promise that creates the action. `compact` renders
 * an icon-only button for table rows.
 */
export default function DockerActionButton({
	start,
	label,
	busyLabel,
	title,
	icon = "update",
	compact = false,
	className = "",
	onFinished,
}) {
	const queryClient = useQueryClient();
	const toast = useToast();
	const [actionId, setActionId] = useState(null);
	const [starting, setStarting] = useState(false);
	const reported = useRef(null);

	const { data: action } = useQuery({
		queryKey: ["docker", "action", actionId],
		queryFn: () => dockerAPI.getAction(actionId).then((res) => res.data),
		enabled: Boolean(actionId),
		refetchInterval: (query) =>
			isDockerActionActive(query.state.data?.status ?? "queued")
				? POLL_MS
				: false,
	});

	useEffect(() => {
		if (!action || isDockerActionActive(action.status)) return;
		if (reported.current === action.id) return;
		reported.current = action.id;
		if (action.status === "completed") {
			toast.success(action.message || `${action.target_name} done`);
		} else {
			toast.error(
				`${action.target_name}: ${action.message || "The action failed"}`,
			);
		}
		queryClient.invalidateQueries({ queryKey: ["docker"] });
		setTimeout(
			() => queryClient.invalidateQueries({ queryKey: ["docker"] }),
			INVENTORY_REFRESH_MS,
		);
		setActionId(null);
		onFinished?.(action);
	}, [action, queryClient, toast, onFinished]);

	const busy = starting || Boolean(actionId);

	const handleClick = async (e) => {
		e.preventDefault();
		e.stopPropagation();
		setStarting(true);
		try {
			const res = await start();
			setActionId(res.data.id);
			queryClient.invalidateQueries({ queryKey: ["docker", "actions"] });
		} catch (err) {
			toast.error(dockerActionRequestError(err));
		} finally {
			setStarting(false);
		}
	};

	const Icon = ICONS[icon] || RefreshCw;
	const text = busy ? busyLabel || "Working…" : label;
	const iconEl = (
		<Icon className={`h-4 w-4 ${busy ? "animate-spin" : ""}`} aria-hidden />
	);

	if (compact) {
		return (
			<button
				type="button"
				onClick={handleClick}
				disabled={busy}
				className={`text-primary-600 hover:text-primary-900 dark:text-primary-400 dark:hover:text-primary-300 inline-flex items-center disabled:opacity-60 ${className}`}
				title={busy ? text : title || label}
				aria-label={busy ? text : title || label}
			>
				{iconEl}
			</button>
		);
	}
	return (
		<button
			type="button"
			onClick={handleClick}
			disabled={busy}
			className={`btn-outline inline-flex items-center gap-2 disabled:opacity-60 ${className}`}
			title={title}
		>
			{iconEl}
			{text}
		</button>
	);
}
