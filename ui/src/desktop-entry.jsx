import React, { lazy, Suspense } from "react";
import { createRoot } from "react-dom/client";
import { installDiagnostics } from "./diagnostics.mjs";
import { fitHostViewport } from "./host-viewport.mjs";
import { DiagnosticBoundary } from "./diagnostics.jsx";
import { ClientRoot } from "./remote-hosts";
import { native } from "./api";
import { QuitPrompt, quitPromptOpen } from "./quit-prompt";
import "./style.css";
import "./controls.css";
import { IconHints } from "./icon-hints.jsx";
import { MouseHabits } from "./typing-focus.js";
import { useTranslation } from "./interface-language.mjs";
import { StartupSplash, StartupStage } from "./startup-splash.jsx";

const Workbench = lazy(() => import("./main.jsx"));

function WorkbenchLoading() {
  const tr = useTranslation();
  return <StartupStage status={tr("正在打开工作台…")} />;
}

installDiagnostics();
fitHostViewport();
// Keep the native menu usable while the workbench is loading or disconnected.
window.cageNativeAction = (command) => {
  if (command === "quit" && quitPromptOpen()) return;
  if (window.cageWorkbenchAction) return window.cageWorkbenchAction(command);
  if (command === "quit") return native("quitNow");
};
createRoot(document.getElementById("root")).render(
  <DiagnosticBoundary>
    <IconHints />
    <MouseHabits />
    <StartupSplash />
    <QuitPrompt />
    <ClientRoot>
      <Suspense
        fallback={<WorkbenchLoading />}
      >
        <Workbench />
      </Suspense>
    </ClientRoot>
  </DiagnosticBoundary>,
);

window.addEventListener("hashchange", () => {
  if (location.hash) location.reload();
});
