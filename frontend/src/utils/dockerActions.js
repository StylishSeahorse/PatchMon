// Docker actions (container updates and image pulls) run on the host's agent
// and report back: queued -> running -> completed | failed.

export const ACTIVE_DOCKER_ACTION_STATUSES = ["queued", "running"];

export const isDockerActionActive = (status) =>
	ACTIVE_DOCKER_ACTION_STATUSES.includes(status);

export const DOCKER_ACTION_LABELS = {
	update_container: "Update container",
	pull_image: "Pull image",
};

const STATUS_META = {
	queued: { label: "Queued", className: "badge-secondary" },
	running: { label: "Running", className: "badge-warning" },
	completed: { label: "Completed", className: "badge-success" },
	failed: { label: "Failed", className: "badge-danger" },
};

export const dockerActionStatusMeta = (status) =>
	STATUS_META[status] || {
		label: status || "Unknown",
		className: "badge-secondary",
	};

// Containers worth offering "Update all" for on a host.
export const containersWithUpdates = (containers = []) =>
	containers.filter((c) =>
		["update_available", "recreate_needed"].includes(c.update_status),
	);

// Who or what started an action, for "by …" text; "" when unknown.
export const dockerActionStarter = ({
	requested_by: requestedBy,
	policy_name: policyName,
	scheduled,
}) => {
	if (policyName) return `policy ${policyName}`;
	if (scheduled)
		return requestedBy ? `${requestedBy}'s schedule` : "a schedule";
	return requestedBy || "";
};

// Today's date, YYYY-MM-DD, in an IANA timezone, offset by whole days.
export const dateInTimezone = (timezone, addDays = 0, now = new Date()) => {
	const parts = new Intl.DateTimeFormat("en-CA", {
		timeZone: timezone || "UTC",
		year: "numeric",
		month: "2-digit",
		day: "2-digit",
	}).format(now);
	const day = new Date(`${parts}T00:00:00Z`);
	day.setUTCDate(day.getUTCDate() + addDays);
	return day.toISOString().slice(0, 10);
};

// The text a failed request shows: the server's message, else the error's own.
export const dockerActionRequestError = (err) =>
	err?.response?.data?.error || err?.message || "Request failed";
