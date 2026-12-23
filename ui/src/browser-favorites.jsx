import { InlineSelect } from "./inline-select";
import { shortcut } from "./platform.mjs";
import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  Folder,
  FolderPlus,
  Pencil,
  Search,
  Star,
  Trash2,
  X,
} from "lucide-react";
import { api } from "./api";
import { Modal } from "./views";
import { modalOpen } from "./modal";
import { onCloseCommand, onCloseMenus } from "./menu-placement.mjs";
import { useTranslation } from "./interface-language.mjs";
import { placeUnder } from "./place-under.mjs";
import { isInert } from "./inert.mjs";
import { withHttps } from "./web-address.mjs";
import { useListMotion } from "./list-motion.mjs";

// The folder list's last entry: a new folder, named in the list's place.
const NEW_FOLDER = "\u0000new-folder";

// The saved page is primary, folder context secondary, management actions quiet.
// Reuse paper/strong/muted/line tokens, 8/12/16px spacing and existing modal forms.
export function BrowserFavorites({ current, ready, onOpen, shortcuts = true, menu = false, returnFocusRef }) {
  const tr = useTranslation();
  const [data, setData] = useState(null);
  const [open, setOpen] = useState(false);
  const [editor, setEditor] = useState(null);
  const [folder, setFolder] = useState("all");
  const [query, setQuery] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const search = useRef();
  const toggle = useRef();
  const editorNode = useRef();
  // The button an editor opened from: it floats under it (the
  // star's 添加收藏 used to open in the middle of the window). Kept apart from the
  // editor, whose fields go to the backend.
  const [editorAnchor, setEditorAnchor] = useState(null);
  const star = useRef();
  const panelNode = useRef();
  const savingRef = useRef(false);
  const state = useRef();
  const favorite = data?.items.find((item) => item.url === current?.url);
  let canSave = false;
  try {
    const url = new URL(current?.url);
    canSave =
      current?.kind === "web" &&
      ["http:", "https:"].includes(url.protocol) &&
      !url.username &&
      !url.password;
  } catch {
    /* Browser internal pages cannot be bookmarked. */
  }
  const load = async () => {
    try {
      setData(await api("/favorites"));
      setError("");
    } catch (e) {
      setError(e.message);
    }
  };
  const addCurrent = () => {
    if (!canSave || !data) return;
    setError("");
    setEditorAnchor(star.current || null);
    setEditor({
      kind: "item",
      ...(favorite || {
        title: current.title || current.url,
        url: current.url,
        folder_id: "",
      }),
    });
  };
  const show = () => {
    setOpen(true);
    void load();
  };
  state.current = { open, editor, addCurrent, show, shortcuts };
  useEffect(() => {
    void load();
  }, []);
  useEffect(() => {
    const add = () => state.current.shortcuts && state.current.addCurrent();
    // The panel would be above a dialog that is open.
    const show = () => state.current.shortcuts && !modalOpen() && state.current.show();
    document.addEventListener("cage-add-favorite", add);
    document.addEventListener("cage-show-favorites", show);
    return () => {
      document.removeEventListener("cage-add-favorite", add);
      document.removeEventListener("cage-show-favorites", show);
    };
  }, []);
  useEffect(() => {
    if (!open) return;
    search.current?.focus();
    const focusButton = () => (returnFocusRef?.current || toggle.current)?.focus();
    let focusGiven = false;
    const key = (event) => {
      if (
        event.key === "Escape" &&
        !event.defaultPrevented &&
        !state.current.editor &&
        !savingRef.current &&
        !isInert(panelNode.current)
      ) {
        event.preventDefault();
        event.stopPropagation();
        setOpen(false);
      }
    };
    document.addEventListener("keydown", key);
    // Its own editor opens over the panel. Any other dialog, and settings,
    // take the focus from the button, to give it back there: not once they
    // have it. Over the open editor it stays in the editor.
    const stopListening = onCloseMenus((event) => {
      if (editorNode.current?.contains(event.target)) return;
      focusGiven = true;
      if (!state.current.editor) focusButton();
      setOpen(false);
    });
    return () => {
      document.removeEventListener("keydown", key);
      stopListening();
      if (!focusGiven) focusButton();
    };
  }, [open, returnFocusRef]);
  // The panel floats under 收藏夹 (place-under.mjs), as the ⋯ menu does.
  useLayoutEffect(() => {
    if (!open) return;
    const place = () => placeUnder(toggle.current, panelNode.current);
    place();
    window.addEventListener("resize", place);
    return () => window.removeEventListener("resize", place);
  }, [open]);
  // Ctrl+W closes one layer: the editor, which listens itself, then the panel.
  const editing = Boolean(editor);
  useEffect(() => {
    if (!open || editing) return;
    return onCloseCommand(() => { if (!savingRef.current) setOpen(false); });
  }, [open, editing]);
  const mutation = async (body) => {
    const next = await api("/favorites", body);
    setData(next);
    return next;
  };
  const run = async (operation) => {
    if (savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    setError("");
    try {
      await operation();
    } catch (e) {
      setError(e.message);
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };
  // 保存 waits for a name and, for a favorite, its address; a bare host is
  // saved as an HTTPS address (UI scan 12-14: no bubble of the browser's own).
  // 新建收藏夹 in the folder list puts a name field in its place (newFolder
  // set): the favourite saves once that has a name too.
  const editorReady = Boolean(editor?.title?.trim() && (editor.kind === "folder" || (editor.url?.trim() && (editor.newFolder === undefined || editor.newFolder.trim()))));
  const save = (event) => {
    event.preventDefault();
    if (!editorReady) return;
    void run(async () => {
      if (editor.kind === "folder") {
        await mutation({
          action: "save_folder",
          id: editor.id || "",
          title: editor.title,
        });
      } else {
        let folderID = editor.folder_id;
        if (editor.newFolder?.trim()) {
          const next = await mutation({
            action: "save_folder",
            title: editor.newFolder.trim(),
          });
          folderID = next.folders.at(-1).id;
          // Made: a retry saves into it, the list shows it again.
          setEditor(({ newFolder: _made, ...draft }) => ({
            ...draft,
            folder_id: folderID,
          }));
        }
        await mutation({
          action: "save",
          id: editor.id || "",
          title: editor.title,
          url: withHttps(editor.url),
          folder_id: folderID,
        });
      }
      setEditor(null);
    });
  };
  const remove = (id, isFolder = false) =>
    run(async () => {
      await mutation({ action: isFolder ? "delete_folder" : "delete", id });
      if (isFolder) setFolder("");
      else setEditor(null);
    });
  const visible = (data?.items || []).filter(
    (item) =>
      (folder === "all" || item.folder_id === folder) &&
      `${item.title} ${item.url}`.toLowerCase().includes(query.toLowerCase()),
  );
  const list = useRef(null);
  useListMotion(list, visible.map((item) => item.id), {
    rows: (node) => [...node.querySelectorAll(":scope > .favorite-row")], height: false, still: `${folder} ${query}`,
  });
  const selectedFolder = data?.folders.find((item) => item.id === folder);
  return (
    <>
      <div className="favorites-actions">
        {current && <button
          ref={star}
          className={`${menu ? "browser-menu-item" : "icon-button"} favorite-star ${favorite ? "saved" : ""}`}
          role={menu ? "menuitem" : undefined}
          aria-label={favorite ? tr("编辑此页收藏") : tr("收藏此页")}
          title={`${favorite ? tr("编辑此页收藏") : tr("收藏此页")} ${shortcut("⌘D")}`}
          disabled={!canSave || !data || !ready}
          onClick={(event) => {
            event.currentTarget.focus();
            addCurrent();
          }}
        >
          <Star size={17} fill={favorite ? "currentColor" : "none"} />
          {menu && <span>{favorite ? tr("编辑此页收藏") : tr("收藏此页")}</span>}
        </button>}
        <button
          ref={toggle}
          className={menu ? "browser-menu-item" : "icon-button"}
          role={menu ? "menuitem" : undefined}
          aria-label={tr("收藏夹")}
          title={`${tr("收藏夹")} ${shortcut("⌘⇧O")}`}
          aria-expanded={open}
          onClick={() => (open ? setOpen(false) : show())}
        >
          <Folder size={17} />
          {menu && <span>{tr("收藏夹")}</span>}
        </button>
      </div>
      {open &&
        createPortal(
          <>
            <div
              className="favorites-dismiss"
              onClick={() => {
                if (!saving) setOpen(false);
              }}
            />
            <section
              ref={panelNode}
              className="favorites-panel"
              role="dialog"
              aria-label={tr("收藏夹")}
              data-browser-dialog
            >
              <header>
                <h2>{tr("收藏夹")}</h2>
                <button
                  className="icon-button"
                  aria-label={tr("新建收藏夹")}
                  title={tr("新建收藏夹")}
                  disabled={!data || saving}
                  onClick={(event) => {
                    setError("");
                    setEditorAnchor(event.currentTarget);
                    setEditor({ kind: "folder", title: "" });
                  }}
                >
                  <FolderPlus size={17} />
                </button>
                <button
                  className="icon-button"
                  aria-label={tr("关闭收藏夹")}
                  onClick={() => setOpen(false)}
                >
                  <X size={17} />
                </button>
              </header>
              <label className="favorites-search">
                <Search size={15} />
                <input
                  ref={search}
                  aria-label={tr("搜索收藏")}
                  placeholder={tr("搜索收藏")}
                  value={query}
                  onChange={(event) => setQuery(event.target.value)}
                />
              </label>
              <div className="favorites-folder-select">
                <InlineSelect
                  aria-label={tr("筛选收藏夹")}
                  value={folder}
                  onValueChange={(next) => setFolder(next)}
                >
                  <option value="all">{tr("全部收藏")}</option>
                  <option value="">{tr("未分类")}</option>
                  {data?.folders.map((item) => (
                    <option key={item.id} value={item.id}>
                      {item.title}
                    </option>
                  ))}
                </InlineSelect>
                {selectedFolder && (
                  <>
                    <button
                      className="icon-button"
                      aria-label={tr("重命名收藏夹")}
                      title={tr("重命名收藏夹")}
                      disabled={saving}
                      onClick={(event) => {
                        setError("");
                        setEditorAnchor(event.currentTarget);
                        setEditor({ kind: "folder", ...selectedFolder });
                      }}
                    >
                      <Pencil size={15} />
                    </button>
                    <button
                      className="icon-button"
                      aria-label={tr("删除收藏夹，收藏移至未分类")}
                      title={tr("删除收藏夹，收藏移至未分类")}
                      disabled={saving}
                      onClick={() => remove(folder, true)}
                    >
                      <Trash2 size={15} />
                    </button>
                  </>
                )}
              </div>
              {error && !editor && (
                <div className="favorites-error" role="alert">
                  {tr(error)}
                  <button onClick={load}>{tr("重试读取")}</button>
                </div>
              )}
              <div className="favorites-list" ref={list}>
                {!data && !error && (
                  <p className="favorites-empty">{tr("正在读取收藏…")}</p>
                )}
                {data && visible.length === 0 && (
                  <div className="favorites-empty">
                    <Star size={24} />
                    <p>{query ? tr("没有匹配的收藏") : tr("这里还没有收藏")}</p>
                  </div>
                )}
                {visible.map((item) => (
                  <div className="favorite-row" key={item.id}>
                    <button
                      className="favorite-link"
                      disabled={!ready || saving}
                      title={item.url}
                      onClick={() =>
                        run(async () => {
                          if (await onOpen(item.url)) setOpen(false);
                        })
                      }
                    >
                      <Star size={15} />
                      <span>
                        <strong>{item.title}</strong>
                        <small>{item.url}</small>
                      </span>
                    </button>
                    <button
                      className="icon-button"
                      aria-label={tr("编辑收藏 {0}", (item.title))}
                      title={tr("编辑收藏")}
                      disabled={saving}
                      onClick={(event) => {
                        setError("");
                        setEditorAnchor(event.currentTarget);
                        setEditor({ kind: "item", ...item });
                      }}
                    >
                      <Pencil size={14} />
                    </button>
                  </div>
                ))}
              </div>
              {data && (
                <footer>
                  {visible.length}{" " + tr("个收藏")}<span>{tr("保存在此环境")}</span>
                </footer>
              )}
            </section>
          </>,
          document.body,
        )}
      {editor &&
        createPortal(
          <div ref={editorNode} className="favorite-editor" data-browser-dialog>
            <Modal
              anchor={editorAnchor?.isConnected ? editorAnchor : undefined}
              title={
                editor.kind === "folder"
                  ? editor.id
                    ? tr("重命名收藏夹")
                    : tr("新建收藏夹")
                  : editor.id
                    ? tr("编辑收藏")
                    : tr("添加收藏")
              }
              onClose={
                saving
                  ? undefined
                  : () => {
                      setEditor(null);
                      setError("");
                    }
              }
              footer={
                <>
                  {editor.kind === "item" && editor.id && (
                    <button
                      className="favorite-remove"
                      disabled={saving}
                      onClick={() => remove(editor.id)}
                    >
                      {tr("删除收藏")}
                    </button>
                  )}
                  <button
                    disabled={saving}
                    onClick={() => {
                      setEditor(null);
                      setError("");
                    }}
                  >
                    {tr("取消")}
                  </button>
                  <button
                    className="primary"
                    type="submit"
                    form="favorite-form"
                    disabled={saving || !editorReady}
                  >
                    {saving ? tr("保存中…") : tr("保存")}
                  </button>
                </>
              }
            >
              <form
                id="favorite-form"
                className="favorite-form"
                noValidate
                onSubmit={save}
              >
                <label>
                  {tr("名称")}
                  <input
                    aria-label={tr("收藏名称")}
                    maxLength={250}
                    value={editor.title}
                    onChange={(event) =>
                      setEditor({ ...editor, title: event.target.value })
                    }
                  />
                </label>
                {editor.kind === "item" && (
                  <>
                    <label>
                      {tr("网址")}
                      <input
                        aria-label={tr("收藏网址")}
                        type="text"
                        inputMode="url"
                        spellCheck={false}
                        autoCapitalize="off"
                        value={editor.url}
                        onChange={(event) =>
                          setEditor({ ...editor, url: event.target.value })
                        }
                      />
                    </label>
                    <label>
                      {tr("收藏夹")}
                      {editor.newFolder === undefined ? (
                        <InlineSelect
                          aria-label={tr("保存到收藏夹")}
                          value={editor.folder_id}
                          onValueChange={(next) =>
                            setEditor(
                              next === NEW_FOLDER
                                ? { ...editor, newFolder: "" }
                                : { ...editor, folder_id: next },
                            )
                          }
                        >
                          <option value="">{tr("未分类")}</option>
                          {data?.folders.map((item) => (
                            <option key={item.id} value={item.id}>
                              {item.title}
                            </option>
                          ))}
                          <option value={NEW_FOLDER}>{tr("新建收藏夹")}</option>
                        </InlineSelect>
                      ) : (
                        <span className="favorites-folder-select">
                          <input
                            aria-label={tr("新收藏夹名称")}
                            autoFocus
                            maxLength={250}
                            placeholder={tr("收藏夹名称")}
                            value={editor.newFolder}
                            onChange={(event) =>
                              setEditor({
                                ...editor,
                                newFolder: event.target.value,
                              })
                            }
                          />
                          <button
                            type="button"
                            className="icon-button"
                            aria-label={tr("取消新建收藏夹")}
                            title={tr("取消新建收藏夹")}
                            onClick={() =>
                              setEditor(({ newFolder: _dropped, ...draft }) => draft)
                            }
                          >
                            <X size={15} />
                          </button>
                        </span>
                      )}
                    </label>
                  </>
                )}
                {error && (
                  <p role="alert" className="favorites-error">
                    {tr(error)}
                  </p>
                )}
              </form>
            </Modal>
          </div>,
          document.body,
        )}
    </>
  );
}
