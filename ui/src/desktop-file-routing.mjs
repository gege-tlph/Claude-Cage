// Shared payload for /browser/upload-* and /input/files/* actions: a request
// of a desktop carries the instance that owns it, so its answer reaches that
// broker even when another desktop has a request of the same ID.
export function fileInputActionPayload(request) {
  const target = request.target || "browser";
  if (target === "browser") return { id: request.id };
  return {
    id: request.id,
    target,
    ...(request.desktop ? { desktop: request.desktop } : {}),
  };
}

// runNativeDesktopChooser answers one desktop upload chooser with the native
// file dialog. It returns "done", or "cancel" when the cancellation did not
// reach the application: the next poll that still reports the chooser then
// repeats only the cancellation, never the user's selection. handed() names
// where the files went, for the status line.
export async function runNativeDesktopChooser({
  request, state, connection, assertConnection, native, api, onStatus, handed,
}) {
  const body = fileInputActionPayload({ ...request, target: "desktop" });
  assertConnection(connection);
  let failed = false;
  if (state !== "cancel") {
    try {
      const selection = await native("chooseUploadFiles", { multiple: request.multiple });
      assertConnection(connection);
      if (!selection.canceled) {
        await native("uploadHostFiles", { target: "desktop", id: request.id, selection: selection.fileSelection });
        assertConnection(connection);
        await api("/input/files/finish", body);
        onStatus?.(handed ? handed() : "所选文件已交给应用，请在应用中确认上传结果", "info");
        return "done";
      }
    } catch (error) {
      assertConnection(connection);
      failed = true;
      onStatus?.(error.message, "error");
    }
  }
  try {
    await api("/input/files/cancel", body);
    return "done";
  } catch (error) {
    assertConnection(connection);
    // A failed upload keeps its own reason; a cancellation the application
    // already took (409) is no news.
    if (!failed && !state && error.status !== 409) onStatus?.(error.message, "error");
    return "cancel";
  }
}
