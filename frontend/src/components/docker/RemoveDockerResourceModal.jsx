import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, Loader2, XCircle } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { dockerAPI, formatError } from "../../utils/api";
import { waitForDockerAction } from "../../utils/dockerActions";
import ModalPortal from "../ui/ModalPortal";

// Per resource type: the API path segment, the noun, and the Docker command
// the agent's removal is equivalent to.
export const DOCKER_RESOURCE_TYPES = {
	container: { path: "containers", noun: "container", command: "docker rm" },
	image: { path: "images", noun: "image", command: "docker rmi" },
	volume: { path: "volumes", noun: "volume", command: "docker volume rm" },
	network: { path: "networks", noun: "network", command: "docker network rm" },
};

const hostLabel = (host) =>
	host?.friendly_name || host?.hostname || "Unknown host";

function resourceTitle(type, r) {
	if (type === "image") return `${r.repository}:${r.tag}`;
	return r.name;
}

function resourceDetails(type, r) {
	switch (type) {
		case "container":
			return [
				["Image", `${r.image_name}:${r.image_tag}`],
				["Host", hostLabel(r.host)],
				["State", r.state || r.status],
			];
		case "image":
			return [
				["Source", r.source],
				["Containers using it", r._count?.docker_containers || 0],
			];
		case "volume":
			return [
				["Driver", r.driver],
				["Host", hostLabel(r.hosts)],
				r.ref_count > 0 ? ["In use by", `${r.ref_count} container(s)`] : null,
			].filter(Boolean);
		case "network":
			return [
				["Driver", r.driver],
				["Scope", r.scope],
				["Host", hostLabel(r.hosts)],
				r.container_count > 0
					? ["Connected containers", r.container_count]
					: null,
			].filter(Boolean);
		default:
			return [];
	}
}

function inUseWarning(type, r) {
	if (type === "container" && r.state === "running") {
		return "This container is running. Docker refuses to remove a running container: stop it first.";
	}
	if (type === "image" && r._count?.docker_containers > 0) {
		return "Containers use this image. Docker refuses to remove it while they exist, unless the image has another tag, in which case only this tag is removed.";
	}
	if (type === "volume" && r.ref_count > 0) {
		return "Containers use this volume. Docker refuses to remove a volume that is in use.";
	}
	if (type === "network" && r.container_count > 0) {
		return "Containers are connected to this network. Docker refuses to remove it until they are disconnected.";
	}
	return null;
}

// RemoveDockerResourceModal confirms and carries out removing a container,
// image, volume or network from its Docker host through the host's agent.
// It can also drop the row from PatchMon's inventory without touching the host.
const RemoveDockerResourceModal = ({ type, resource, onClose, onRemoved }) => {
	const meta = DOCKER_RESOURCE_TYPES[type];
	const [phase, setPhase] = useState("confirm"); // confirm | working | failed
	const [error, setError] = useState(null);
	const [hostId, setHostId] = useState("");
	const abortRef = useRef(null);

	useEffect(() => () => abortRef.current?.abort(), []);

	// Images are shared between hosts: list the hosts that have this one.
	const { data: imageDetail, isLoading: hostsLoading } = useQuery({
		queryKey: ["docker", "image", resource.id],
		queryFn: async () => (await dockerAPI.getImage(resource.id)).data,
		enabled: type === "image",
	});
	const imageHosts = imageDetail?.hosts || [];
	useEffect(() => {
		if (type === "image" && !hostId && imageHosts.length === 1) {
			setHostId(imageHosts[0].id);
		}
	}, [type, hostId, imageHosts]);

	const working = phase === "working";
	const needsHost = type === "image" && !hostId;

	const removeFromHost = async () => {
		setPhase("working");
		setError(null);
		const controller = new AbortController();
		abortRef.current = controller;
		try {
			const res = await dockerAPI.removeResource(
				meta.path,
				resource.id,
				type === "image" ? hostId : undefined,
			);
			let action = res.data.action;
			if (action.status === "pending") {
				action = await waitForDockerAction(action.id, {
					getAction: dockerAPI.getAction,
					signal: controller.signal,
				});
			}
			if (action.status === "succeeded") {
				onRemoved({ type, onHost: true, resource });
				return;
			}
			setError(
				action.error_message || `Docker did not remove the ${meta.noun}.`,
			);
			setPhase("failed");
		} catch (err) {
			if (err?.name === "AbortError") return;
			setError(err.response?.data?.action?.error_message || formatError(err));
			setPhase("failed");
		}
	};

	const removeFromInventory = async () => {
		setPhase("working");
		setError(null);
		try {
			await dockerAPI.deleteFromInventory(meta.path, resource.id);
			onRemoved({ type, onHost: false, resource });
		} catch (err) {
			setError(formatError(err));
			setPhase("failed");
		}
	};

	const warning = inUseWarning(type, resource);

	return (
		<ModalPortal>
			<div className="fixed inset-0 bg-black bg-opacity-50 flex items-center justify-center z-[120]">
				<div
					className="bg-white dark:bg-secondary-800 rounded-lg p-6 max-w-md w-full mx-4"
					role="dialog"
					aria-modal="true"
					aria-labelledby="remove-docker-resource-title"
				>
					<div className="flex items-start mb-4">
						<div className="flex-shrink-0">
							<AlertTriangle className="h-6 w-6 text-red-600" />
						</div>
						<div className="ml-3 flex-1 min-w-0">
							<h3
								id="remove-docker-resource-title"
								className="text-lg font-medium text-secondary-900 dark:text-white"
							>
								Remove {meta.noun}
							</h3>
							<div className="mt-2 text-sm text-secondary-600 dark:text-white">
								<p className="mb-2">
									PatchMon asks the host's agent to remove this {meta.noun} from
									the host, the same as <code>{meta.command}</code>. This cannot
									be undone.
								</p>
								<div className="bg-secondary-100 dark:bg-secondary-700 p-3 rounded-md">
									<p className="font-medium text-secondary-900 dark:text-white break-all">
										{resourceTitle(type, resource)}
									</p>
									{resourceDetails(type, resource).map(([label, value]) => (
										<p
											key={label}
											className="text-xs text-secondary-600 dark:text-white mt-1"
										>
											{label}: {value}
										</p>
									))}
								</div>

								{type === "image" && (
									<div className="mt-3">
										<label
											htmlFor="remove-image-host"
											className="block text-xs font-medium text-secondary-700 dark:text-secondary-200 mb-1"
										>
											Remove from host
										</label>
										{hostsLoading ? (
											<p className="text-xs">Loading hosts…</p>
										) : imageHosts.length === 0 ? (
											<p className="text-xs">
												No host reports this image any more. You can still
												remove it from the inventory.
											</p>
										) : (
											<select
												id="remove-image-host"
												value={hostId}
												onChange={(e) => setHostId(e.target.value)}
												disabled={working}
												className="w-full rounded-md border border-secondary-300 dark:border-secondary-600 bg-white dark:bg-secondary-700 px-2 py-1 text-sm"
											>
												<option value="">Choose a host…</option>
												{imageHosts.map((h) => (
													<option key={h.id} value={h.id}>
														{hostLabel(h)}
													</option>
												))}
											</select>
										)}
									</div>
								)}

								{warning && (
									<p className="mt-3 text-amber-700 dark:text-amber-400">
										{warning}
									</p>
								)}

								{working && (
									<p
										className="mt-3 flex items-center gap-2 text-secondary-700 dark:text-secondary-200"
										role="status"
									>
										<Loader2 className="h-4 w-4 animate-spin" />
										Waiting for the agent…
									</p>
								)}

								{phase === "failed" && error && (
									<div
										className="mt-3 flex items-start gap-2 rounded-md bg-red-50 dark:bg-red-900/30 p-3 text-red-700 dark:text-red-300"
										role="alert"
									>
										<XCircle className="h-4 w-4 mt-0.5 flex-shrink-0" />
										<span className="min-w-0 break-words [overflow-wrap:anywhere]">{error}</span>
									</div>
								)}
							</div>
						</div>
					</div>
					<div className="mt-5 sm:mt-4 flex flex-col-reverse sm:flex-row sm:justify-end gap-3">
						<button
							type="button"
							onClick={onClose}
							className="w-full sm:w-auto inline-flex justify-center rounded-md border border-secondary-300 dark:border-secondary-600 shadow-sm px-4 py-2 bg-white dark:bg-secondary-700 text-sm font-medium text-secondary-700 dark:text-secondary-200 hover:bg-secondary-50 dark:hover:bg-secondary-600"
						>
							{working ? "Close" : "Cancel"}
						</button>
						<button
							type="button"
							onClick={removeFromInventory}
							disabled={working}
							title="Remove the entry from PatchMon only. It comes back on the agent's next report if the resource still exists on the host."
							className="w-full sm:w-auto inline-flex justify-center rounded-md border border-secondary-300 dark:border-secondary-600 shadow-sm px-4 py-2 bg-white dark:bg-secondary-700 text-sm font-medium text-secondary-700 dark:text-secondary-200 hover:bg-secondary-50 dark:hover:bg-secondary-600 disabled:opacity-50 disabled:cursor-not-allowed"
						>
							Inventory only
						</button>
						<button
							type="button"
							onClick={removeFromHost}
							disabled={working || needsHost}
							className="w-full sm:w-auto inline-flex justify-center items-center gap-1 rounded-md border border-transparent shadow-sm px-4 py-2 bg-red-600 text-sm font-medium text-white hover:bg-red-700 disabled:opacity-50 disabled:cursor-not-allowed"
						>
							{phase === "failed" ? "Try again" : "Remove from host"}
						</button>
					</div>
				</div>
			</div>
		</ModalPortal>
	);
};

export default RemoveDockerResourceModal;
