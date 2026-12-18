import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import RemoveDockerResourceModal from "../../components/docker/RemoveDockerResourceModal";
import { dockerAPI } from "../../utils/api";
import { waitForDockerAction } from "../../utils/dockerActions";

vi.mock("../../utils/api", () => ({
	dockerAPI: {
		removeResource: vi.fn(),
		getAction: vi.fn(),
		getImage: vi.fn(),
		deleteFromInventory: vi.fn(),
	},
	formatError: (err) => err.response?.data?.error || err.message,
}));
vi.mock("../../utils/dockerActions", () => ({
	waitForDockerAction: vi.fn(),
}));

const container = {
	id: "c1",
	name: "web",
	image_name: "nginx",
	image_tag: "1.27",
	state: "exited",
	host: { friendly_name: "docker-01" },
};

const renderModal = (props) => {
	const onRemoved = vi.fn();
	const onClose = vi.fn();
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<RemoveDockerResourceModal
				onClose={onClose}
				onRemoved={onRemoved}
				{...props}
			/>
		</QueryClientProvider>,
	);
	return { onRemoved, onClose };
};

const removeButton = () =>
	screen.getByRole("button", { name: /remove from host|try again/i });

describe("RemoveDockerResourceModal", () => {
	beforeEach(() => {
		vi.clearAllMocks();
	});

	it("explains that the host is changed, not just the inventory", () => {
		renderModal({ type: "container", resource: container });
		expect(
			screen.getByText(/remove this container from\s+the host/i),
		).toBeInTheDocument();
		expect(screen.getByText("docker rm")).toBeInTheDocument();
		expect(screen.getByText("Host: docker-01")).toBeInTheDocument();
	});

	it("removes a container from its host", async () => {
		dockerAPI.removeResource.mockResolvedValue({
			data: { action: { id: "a1", status: "pending" } },
		});
		waitForDockerAction.mockResolvedValue({ id: "a1", status: "succeeded" });
		const { onRemoved } = renderModal({
			type: "container",
			resource: container,
		});

		fireEvent.click(removeButton());

		await waitFor(() => expect(onRemoved).toHaveBeenCalled());
		expect(dockerAPI.removeResource).toHaveBeenCalledWith(
			"containers",
			"c1",
			undefined,
		);
		expect(waitForDockerAction).toHaveBeenCalledWith(
			"a1",
			expect.objectContaining({ getAction: dockerAPI.getAction }),
		);
		expect(onRemoved).toHaveBeenCalledWith(
			expect.objectContaining({ type: "container", onHost: true }),
		);
	});

	it("shows Docker's error when the agent could not remove it", async () => {
		dockerAPI.removeResource.mockResolvedValue({
			data: { action: { id: "a1", status: "pending" } },
		});
		waitForDockerAction.mockResolvedValue({
			id: "a1",
			status: "failed",
			error_message: "cannot remove container: container is running",
		});
		const { onRemoved } = renderModal({
			type: "container",
			resource: { ...container, state: "running" },
		});
		expect(
			screen.getByText(/docker refuses to remove a running container/i),
		).toBeInTheDocument();

		fireEvent.click(removeButton());

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"cannot remove container: container is running",
		);
		expect(onRemoved).not.toHaveBeenCalled();
		expect(screen.getByRole("button", { name: "Try again" })).toBeEnabled();
	});

	it("shows the server's refusal when the agent is offline", async () => {
		dockerAPI.removeResource.mockRejectedValue({
			response: {
				status: 409,
				data: {
					error:
						"The host's agent is not connected, so the volume cannot be removed.",
				},
			},
		});
		renderModal({
			type: "volume",
			resource: {
				id: "v1",
				name: "data",
				driver: "local",
				hosts: { friendly_name: "docker-01" },
			},
		});

		fireEvent.click(removeButton());

		expect(await screen.findByRole("alert")).toHaveTextContent(
			/agent is not connected/,
		);
		expect(waitForDockerAction).not.toHaveBeenCalled();
	});

	it("asks which host to remove an image from", async () => {
		dockerAPI.getImage.mockResolvedValue({
			data: {
				hosts: [
					{ id: "h1", friendly_name: "docker-01" },
					{ id: "h2", friendly_name: "docker-02" },
				],
			},
		});
		dockerAPI.removeResource.mockResolvedValue({
			data: { action: { id: "a2", status: "succeeded" } },
		});
		const { onRemoved } = renderModal({
			type: "image",
			resource: {
				id: "i1",
				repository: "nginx",
				tag: "1.27",
				source: "docker-hub",
			},
		});

		const select = await screen.findByLabelText("Remove from host");
		expect(removeButton()).toBeDisabled();
		fireEvent.change(select, { target: { value: "h2" } });
		fireEvent.click(removeButton());

		await waitFor(() => expect(onRemoved).toHaveBeenCalled());
		expect(dockerAPI.removeResource).toHaveBeenCalledWith("images", "i1", "h2");
		expect(waitForDockerAction).not.toHaveBeenCalled();
	});

	it("can remove the entry from the inventory only", async () => {
		dockerAPI.deleteFromInventory.mockResolvedValue({
			data: { success: true },
		});
		const { onRemoved } = renderModal({
			type: "network",
			resource: {
				id: "n1",
				name: "backend",
				driver: "bridge",
				scope: "local",
				hosts: null,
			},
		});

		fireEvent.click(screen.getByRole("button", { name: "Inventory only" }));

		await waitFor(() => expect(onRemoved).toHaveBeenCalled());
		expect(dockerAPI.deleteFromInventory).toHaveBeenCalledWith(
			"networks",
			"n1",
		);
		expect(dockerAPI.removeResource).not.toHaveBeenCalled();
		expect(onRemoved).toHaveBeenCalledWith(
			expect.objectContaining({ type: "network", onHost: false }),
		);
	});
});
