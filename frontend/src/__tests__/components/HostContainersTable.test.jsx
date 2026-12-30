import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import HostContainersTable from "../../components/docker/HostContainersTable";
import { dockerAPI } from "../../utils/api";

const auth = { canManageDocker: () => true };
const toast = { success: vi.fn(), error: vi.fn() };
vi.mock("../../contexts/AuthContext", () => ({ useAuth: () => auth }));
vi.mock("../../contexts/ToastContext", () => ({ useToast: () => toast }));
vi.mock("../../contexts/SettingsContext", () => ({
	useSettings: () => ({ settings: { timezone: "Europe/London" } }),
}));
vi.mock("../../utils/api", () => ({
	dockerAPI: {
		listActions: vi.fn(),
		listUpdateSchedules: vi.fn(),
		createUpdateSchedule: vi.fn(),
		deleteUpdateSchedule: vi.fn(),
		updateContainer: vi.fn(),
	},
	formatRelativeTime: () => "just now",
	formatDate: (d) => d,
}));

const containers = [
	{ id: "1", name: "web", image: "nginx:1", update_status: "update_available" },
	{ id: "2", name: "api", image: "api:1", update_status: "up_to_date" },
	{ id: "3", name: "db", image: "mysql:8.4", update_status: "recreate_needed" },
];

const renderTable = () =>
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<HostContainersTable hostId="h1" containers={containers} />
			</MemoryRouter>
		</QueryClientProvider>,
	);

describe("HostContainersTable", () => {
	beforeEach(() => {
		vi.clearAllMocks();
		auth.canManageDocker = () => true;
		dockerAPI.listActions.mockResolvedValue({ data: { actions: [] } });
		dockerAPI.listUpdateSchedules.mockResolvedValue({
			data: { schedules: [], timezone: "Europe/London" },
		});
		dockerAPI.updateContainer.mockResolvedValue({ data: { id: "a1" } });
		dockerAPI.createUpdateSchedule.mockResolvedValue({ data: { id: "s1" } });
	});

	it("updates only the selected containers", async () => {
		renderTable();
		expect(screen.getByRole("button", { name: "Update now" })).toBeDisabled();
		fireEvent.click(screen.getByLabelText("Select api"));
		fireEvent.click(screen.getByLabelText("Select db"));
		fireEvent.click(screen.getByRole("button", { name: "Update now" }));
		await waitFor(() =>
			expect(dockerAPI.updateContainer.mock.calls).toEqual([["2"], ["3"]]),
		);
		expect(
			await screen.findByText("Select containers to update"),
		).toBeInTheDocument();
	});

	it("schedules every container with an update, weekly", async () => {
		renderTable();
		fireEvent.click(screen.getByText("Select all with updates (2)"));
		fireEvent.click(screen.getByRole("button", { name: "Schedule" }));
		const dialog = screen.getByRole("dialog");
		expect(dialog).toHaveTextContent("web, db");
		fireEvent.change(screen.getByLabelText("Repeat"), {
			target: { value: "weekly" },
		});
		const submit = screen.getAllByRole("button", { name: "Schedule" }).at(-1);
		expect(submit).toBeDisabled();
		fireEvent.click(screen.getByRole("button", { name: "Sun" }));
		fireEvent.click(submit);
		await waitFor(() =>
			expect(dockerAPI.createUpdateSchedule).toHaveBeenCalledWith({
				host_id: "h1",
				container_ids: ["1", "3"],
				recurrence_cron: "0 3 * * 0",
			}),
		);
	});

	it("schedules once at a date and time", async () => {
		renderTable();
		fireEvent.click(screen.getByLabelText("Select web"));
		fireEvent.click(screen.getByRole("button", { name: "Schedule" }));
		fireEvent.change(screen.getByLabelText("Date"), {
			target: { value: "2099-01-31" },
		});
		fireEvent.click(screen.getByRole("button", { name: "PM" }));
		fireEvent.click(screen.getAllByRole("button", { name: "Schedule" }).at(-1));
		await waitFor(() =>
			expect(dockerAPI.createUpdateSchedule).toHaveBeenCalledWith({
				host_id: "h1",
				container_ids: ["1"],
				run_at: "2099-01-31T15:00",
			}),
		);
	});

	it("lists scheduled updates and cancels one", async () => {
		dockerAPI.listUpdateSchedules.mockResolvedValue({
			data: {
				timezone: "Europe/London",
				schedules: [
					{
						id: "s1",
						container_names: ["web", "db"],
						recurrence_cron: "0 3 * * 0",
						next_run_at: "2099-01-04T03:00:00Z",
					},
				],
			},
		});
		dockerAPI.deleteUpdateSchedule.mockResolvedValue({ data: {} });
		renderTable();
		expect(
			await screen.findByText(/Every Sunday at 03:00 \(Europe\/London\)/),
		).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: /Cancel the sched/ }));
		await waitFor(() =>
			expect(dockerAPI.deleteUpdateSchedule).toHaveBeenCalledWith("s1"),
		);
	});

	it("offers no updates to users who cannot manage Docker", () => {
		auth.canManageDocker = () => false;
		renderTable();
		expect(screen.getByText("web")).toBeInTheDocument();
		expect(screen.queryByLabelText("Select web")).not.toBeInTheDocument();
		expect(screen.queryByText("Update now")).not.toBeInTheDocument();
	});
});
