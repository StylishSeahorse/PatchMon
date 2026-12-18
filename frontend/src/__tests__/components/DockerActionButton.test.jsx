import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import DockerActionButton from "../../components/docker/DockerActionButton";
import { dockerAPI } from "../../utils/api";

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));

vi.mock("../../contexts/ToastContext", () => ({
	useToast: () => toast,
}));
vi.mock("../../utils/api", () => ({
	dockerAPI: { getAction: vi.fn() },
}));

const renderButton = (props) => {
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={queryClient}>
			<DockerActionButton
				label="Update container"
				busyLabel="Updating…"
				{...props}
			/>
		</QueryClientProvider>,
	);
};

describe("DockerActionButton", () => {
	beforeEach(() => {
		vi.clearAllMocks();
	});

	it("starts the action, shows it running, and reports the agent's result", async () => {
		const start = vi
			.fn()
			.mockResolvedValue({ data: { id: "a1", status: "queued" } });
		dockerAPI.getAction.mockResolvedValue({
			data: {
				id: "a1",
				status: "completed",
				target_name: "web",
				message: "Updated web to the newest nginx:1.27",
			},
		});
		const onFinished = vi.fn();
		renderButton({ start, onFinished });

		fireEvent.click(screen.getByRole("button", { name: /update container/i }));
		expect(start).toHaveBeenCalledTimes(1);

		await waitFor(() =>
			expect(toast.success).toHaveBeenCalledWith(
				"Updated web to the newest nginx:1.27",
			),
		);
		expect(dockerAPI.getAction).toHaveBeenCalledWith("a1");
		expect(onFinished).toHaveBeenCalledWith(
			expect.objectContaining({ id: "a1", status: "completed" }),
		);
		// Ready for another run once finished.
		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: /update container/i }),
			).not.toBeDisabled(),
		);
	});

	it("shows the agent's reason when the update fails", async () => {
		const start = vi.fn().mockResolvedValue({ data: { id: "a2" } });
		dockerAPI.getAction.mockResolvedValue({
			data: {
				id: "a2",
				status: "failed",
				target_name: "web",
				message: "start web: port is already allocated",
			},
		});
		renderButton({ start });
		fireEvent.click(screen.getByRole("button", { name: /update container/i }));
		await waitFor(() =>
			expect(toast.error).toHaveBeenCalledWith(
				"web: start web: port is already allocated",
			),
		);
		expect(toast.success).not.toHaveBeenCalled();
	});

	it("shows the server's refusal without polling", async () => {
		const start = vi.fn().mockRejectedValue({
			response: { data: { error: "The agent on web-01 is not connected" } },
		});
		renderButton({ start });
		fireEvent.click(screen.getByRole("button", { name: /update container/i }));
		await waitFor(() =>
			expect(toast.error).toHaveBeenCalledWith(
				"The agent on web-01 is not connected",
			),
		);
		expect(dockerAPI.getAction).not.toHaveBeenCalled();
	});

	it("is disabled and says so while the action runs", async () => {
		const start = vi.fn().mockResolvedValue({ data: { id: "a3" } });
		dockerAPI.getAction.mockResolvedValue({
			data: { id: "a3", status: "running", target_name: "web" },
		});
		renderButton({ start });
		fireEvent.click(screen.getByRole("button", { name: /update container/i }));
		const busy = await screen.findByRole("button", { name: /updating/i });
		expect(busy).toBeDisabled();
		expect(toast.success).not.toHaveBeenCalled();
	});
});
