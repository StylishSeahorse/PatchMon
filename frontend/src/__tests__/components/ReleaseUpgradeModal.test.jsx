import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import ReleaseUpgradeModal from "../../components/patching/ReleaseUpgradeModal";
import { parseDebianRelease } from "../../utils/debianRelease";
import { patchingAPI } from "../../utils/patchingApi";

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
const navigate = vi.hoisted(() => vi.fn());

vi.mock("../../contexts/ToastContext", () => ({ useToast: () => toast }));
vi.mock("../../utils/patchingApi", () => ({
	patchingAPI: { trigger: vi.fn() },
}));
vi.mock("react-router-dom", () => ({ useNavigate: () => navigate }));
vi.mock("../../components/ui/ModalPortal", () => ({
	default: ({ children }) => children,
}));

const host = {
	id: "h1",
	friendly_name: "web-01",
	os_type: "Debian GNU/Linux",
	os_version: "12 (bookworm)",
};
const release = parseDebianRelease(host.os_type, host.os_version);

describe("ReleaseUpgradeModal", () => {
	beforeEach(() => vi.clearAllMocks());

	it("needs the backup confirmed, then starts the checks and dry run", async () => {
		patchingAPI.trigger.mockResolvedValue({ patch_run_id: "run-1" });
		const onClose = vi.fn();
		render(
			<ReleaseUpgradeModal host={host} release={release} onClose={onClose} />,
		);

		expect(
			screen.getByRole("heading", { name: /upgrade to debian 13 \(trixie\)/i }),
		).toBeInTheDocument();
		const start = screen.getByRole("button", {
			name: /run checks and dry run/i,
		});
		expect(start).toBeDisabled();

		fireEvent.click(screen.getByLabelText(/snapshot or backup/i));
		expect(start).not.toBeDisabled();
		fireEvent.click(start);

		await waitFor(() =>
			expect(navigate).toHaveBeenCalledWith("/patching/runs/run-1"),
		);
		expect(patchingAPI.trigger).toHaveBeenCalledWith(
			"h1",
			"release_upgrade",
			null,
			null,
			{ dry_run: true, target_release: "trixie" },
		);
		expect(onClose).toHaveBeenCalled();
	});

	it("shows the server's refusal and stays open", async () => {
		patchingAPI.trigger.mockRejectedValue({
			response: {
				data: { error: "Release upgrades are only available for Debian hosts" },
			},
		});
		const onClose = vi.fn();
		render(
			<ReleaseUpgradeModal host={host} release={release} onClose={onClose} />,
		);
		fireEvent.click(screen.getByLabelText(/snapshot or backup/i));
		fireEvent.click(
			screen.getByRole("button", { name: /run checks and dry run/i }),
		);
		await waitFor(() =>
			expect(toast.error).toHaveBeenCalledWith(
				"Release upgrades are only available for Debian hosts",
			),
		);
		expect(onClose).not.toHaveBeenCalled();
		expect(navigate).not.toHaveBeenCalled();
	});
});
