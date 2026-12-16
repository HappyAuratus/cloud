import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { appI18n } from "@/lib/workflows/test/i18n-instance";
import { AppI18nProvider } from "@/lib/workflows/test/i18n";
import { WorkflowManager } from "./workflow-manager";

void appI18n;

describe("WorkflowManager archive confirmation", () => {
  it("explains that existing run links and frozen graphs survive archiving", async () => {
    const user = userEvent.setup();
    const onDelete = vi.fn();
    render(
      <AppI18nProvider>
        <WorkflowManager
          workflows={[{ id: "wf-1", name: "巡检" }]}
          libraryLoaded
          selectedWorkflowId="wf-1"
          error={null}
          onSelect={vi.fn()}
          onCreate={vi.fn(async () => true)}
          onCopy={vi.fn(async () => true)}
          onRename={vi.fn(async () => true)}
          onDelete={onDelete}
          onImport={vi.fn()}
          onExport={vi.fn()}
        />
      </AppI18nProvider>,
    );

    await user.click(screen.getByRole("button", { name: "打开巡检的操作菜单" }));
    await user.click(await screen.findByRole("menuitem", { name: "删除" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent("删除后，该工作流及其运行不再出现在列表中");
    expect(dialog).toHaveTextContent("已有运行仍可通过运行链接查看，冻结的图不会改变");
    expect(dialog).not.toHaveTextContent("永久删除");

    await user.click(screen.getByRole("button", { name: "删除" }));
    expect(onDelete).toHaveBeenCalledWith("wf-1");
  });
});