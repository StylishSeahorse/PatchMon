import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import DockerActionsList from "../../components/docker/DockerActionsList";
import { dockerAPI } from "../../utils/api";

vi.mock("../../utils/api", () => ({
	dockerAPI: { listActions: vi.fn() },
	formatRelativeTime: () => "just now",
}));

describe("DockerActionsList", () => {
	it("credits the person or the policy that started each action", async () => {
		dockerAPI.listActions.mockResolvedValue({
			data: {
				actions: [
					{
						id: "1",
						action: "update_container",
						target_name: "web",
						status: "completed",
						message: "Updated web to the newest nginx:1.27",
						requested_by: "alice",
						created_at: "2026-12-18T01:00:00Z",
					},
					{
						id: "2",
						action: "update_container",
						target_name: "api",
						status: "running",
						policy_name: "Nightly",
						created_at: "2026-12-18T01:02:00Z",
					},
				],
			},
		});
		render(
			<QueryClientProvider client={new QueryClient()}>
				<DockerActionsList hostId="h1" />
			</QueryClientProvider>,
		);
		expect(await screen.findByText(/by alice/)).toBeInTheDocument();
		expect(screen.getByText(/by policy Nightly/)).toBeInTheDocument();
		expect(screen.getByText("Running")).toBeInTheDocument();
		expect(dockerAPI.listActions).toHaveBeenCalledWith({
			host_id: "h1",
			limit: 10,
		});
	});
});
