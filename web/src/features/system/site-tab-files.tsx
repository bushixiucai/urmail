import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Archive,
  ChevronRight,
  Copy,
  Download,
  FileCode2,
  FilePlus2,
  Folder,
  FolderInput,
  FolderPlus,
  History,
  Image as ImageIcon,
  ListChecks,
  Pencil,
  RefreshCw,
  RotateCcw,
  Save,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import { formatBytes } from "@/lib/format-bytes";
import { formatH23DateTime } from "@/lib/format-h23";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  deployCaddySiteZip,
  fsCompress,
  fsCopy,
  fsDelete,
  fsDownloadUrl,
  fsExportZipUrl,
  fsExtract,
  fsList,
  fsMkdir,
  fsMove,
  fsRead,
  fsRename,
  fsUpload,
  fsWrite,
  listSiteReleases,
  rollbackSiteRelease,
  type SiteFSEntry,
  type SiteRelease,
} from "./caddy-acme-api";

interface Props {
  siteId: number;
  siteKey: string;
}

interface EditorTab {
  path: string;
  name: string;
  content: string;
  original: string;
  saving: boolean;
}

export function SiteTabFiles({ siteId, siteKey }: Props) {
  const { t } = useTranslation();
  const errorMessage = useApiErrorMessage();

  const [currentDir, setCurrentDir] = useState("");
  const [entries, setEntries] = useState<SiteFSEntry[]>([]);
  const [siteFileCount, setSiteFileCount] = useState(0);
  const [siteTotalBytes, setSiteTotalBytes] = useState(0);
  const [batchMode, setBatchMode] = useState(false);
  const [selectedPaths, setSelectedPaths] = useState<string[]>([]);

  const toggleBatchMode = () => {
    if (batchMode) {
      setSelectedPaths([]);
      setBatchMode(false);
    } else {
      setBatchMode(true);
    }
  };
  const [loading, setLoading] = useState(false);
  const [errorText, setErrorText] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<string | null>(null);

  // Multi-tab editor
  const [editorTabs, setEditorTabs] = useState<EditorTab[]>([]);
  const [activeEditorPath, setActiveEditorPath] = useState<string | null>(null);

  // Image preview
  const [previewImage, setPreviewImage] = useState<{
    path: string;
    dataUrl: string;
  } | null>(null);

  // Modals: new file/folder, rename, copy/move, compress, releases
  const [createModal, setCreateModal] = useState<"file" | "folder" | null>(
    null,
  );
  const [createName, setCreateName] = useState("");
  const [renameTarget, setRenameTarget] = useState<SiteFSEntry | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [transferModal, setTransferModal] = useState<"copy" | "move" | null>(
    null,
  );
  const [transferDest, setTransferDest] = useState("");
  const [compressOpen, setCompressOpen] = useState(false);
  const [compressName, setCompressName] = useState("archive.zip");
  const [releasesOpen, setReleasesOpen] = useState(false);
  const [releases, setReleases] = useState<SiteRelease[]>([]);

  const loadDir = useCallback(
    async (dir = currentDir) => {
      setLoading(true);
      setErrorText(null);
      try {
        const res = await fsList(siteId, dir);
        setCurrentDir(res.rel_dir ?? "");
        setEntries(res.entries ?? []);
        setSiteFileCount(res.site_file_count);
        setSiteTotalBytes(res.site_total_bytes);
        setSelectedPaths([]);
      } catch (err) {
        setErrorText(errorMessage(err));
      } finally {
        setLoading(false);
      }
    },
    [siteId, currentDir, errorMessage],
  );

  useEffect(() => {
    void loadDir("");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [siteId]);

  const joinPath = (base: string, name: string) =>
    base ? `${base}/${name}` : name;

  const openEntry = async (entry: SiteFSEntry) => {
    if (entry.is_dir) {
      await loadDir(entry.path);
      return;
    }
    if (entry.is_image) {
      try {
        const res = await fsRead(siteId, entry.path, true);
        setPreviewImage({
          path: entry.path,
          dataUrl: `data:${res.mime};base64,${res.content}`,
        });
      } catch (err) {
        setErrorText(errorMessage(err));
      }
      return;
    }
    if (entry.is_text) {
      const existing = editorTabs.find((x) => x.path === entry.path);
      if (existing) {
        setActiveEditorPath(existing.path);
        return;
      }
      try {
        const res = await fsRead(siteId, entry.path, false);
        setEditorTabs((prev) => [
          ...prev,
          {
            path: entry.path,
            name: entry.name,
            content: res.content,
            original: res.content,
            saving: false,
          },
        ]);
        setActiveEditorPath(entry.path);
      } catch (err) {
        setErrorText(errorMessage(err));
      }
    }
  };

  const saveEditorTab = useCallback(
    async (tabPath: string) => {
      const tab = editorTabs.find((x) => x.path === tabPath);
      if (!tab) return;
      setEditorTabs((prev) =>
        prev.map((x) => (x.path === tabPath ? { ...x, saving: true } : x)),
      );
      setErrorText(null);
      try {
        await fsWrite(siteId, tab.path, tab.content);
        setEditorTabs((prev) =>
          prev.map((x) =>
            x.path === tabPath
              ? { ...x, original: x.content, saving: false }
              : x,
          ),
        );
        setFeedback(t("site_workbench.files_saved", { path: tab.path }));
        await loadDir(currentDir);
      } catch (err) {
        setErrorText(errorMessage(err));
        setEditorTabs((prev) =>
          prev.map((x) => (x.path === tabPath ? { ...x, saving: false } : x)),
        );
      }
    },
    [editorTabs, siteId, currentDir, loadDir, errorMessage, t],
  );

  const activeTab = editorTabs.find((x) => x.path === activeEditorPath) ?? null;

  const handleUploadFiles = async (files: FileList | null) => {
    if (!files || files.length === 0) return;
    setErrorText(null);
    setFeedback(null);
    try {
      const res = await fsUpload(siteId, currentDir, Array.from(files));
      setFeedback(t("site_workbench.files_uploaded", { count: res.uploaded }));
      await loadDir(currentDir);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleZipDeploy = async (file: File | undefined) => {
    if (!file) return;
    setErrorText(null);
    setFeedback(null);
    try {
      const res = await deployCaddySiteZip(siteId, file);
      setFeedback(
        t("site_workbench.files_zip_deployed", {
          count: res.result?.file_count ?? 0,
        }),
      );
      await loadDir("");
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleCreate = async () => {
    const name = createName.trim();
    if (!name || !createModal) return;
    const target = joinPath(currentDir, name);
    setErrorText(null);
    try {
      if (createModal === "folder") {
        await fsMkdir(siteId, target);
      } else {
        await fsWrite(siteId, target, "");
      }
      setCreateModal(null);
      setCreateName("");
      await loadDir(currentDir);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleRename = async () => {
    if (!renameTarget || !renameValue.trim()) return;
    const parent = renameTarget.path.includes("/")
      ? renameTarget.path.slice(0, renameTarget.path.lastIndexOf("/"))
      : "";
    const toPath = joinPath(parent, renameValue.trim());
    setErrorText(null);
    try {
      await fsRename(siteId, renameTarget.path, toPath);
      setRenameTarget(null);
      await loadDir(currentDir);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleDeletePaths = async (paths: string[], exitBatch = false) => {
    if (paths.length === 0) return;
    setErrorText(null);
    try {
      await fsDelete(siteId, paths);
      setFeedback(t("site_workbench.files_deleted", { count: paths.length }));
      if (exitBatch) {
        setBatchMode(false);
      }
      await loadDir(currentDir);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleTransfer = async () => {
    if (!transferModal || selectedPaths.length === 0) return;
    setErrorText(null);
    try {
      if (transferModal === "copy") {
        await fsCopy(siteId, selectedPaths, transferDest.trim());
        setFeedback(
          t("site_workbench.files_copied", { count: selectedPaths.length }),
        );
      } else {
        await fsMove(siteId, selectedPaths, transferDest.trim());
        setFeedback(
          t("site_workbench.files_moved", { count: selectedPaths.length }),
        );
      }
      setTransferModal(null);
      setBatchMode(false);
      await loadDir(currentDir);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleCompress = async () => {
    const out = compressName.trim();
    if (!out) return;
    const outPath = joinPath(
      currentDir,
      out.endsWith(".zip") ? out : `${out}.zip`,
    );
    setErrorText(null);
    try {
      await fsCompress(siteId, selectedPaths, outPath);
      setCompressOpen(false);
      setBatchMode(false);
      setFeedback(t("site_workbench.files_compressed", { path: outPath }));
      await loadDir(currentDir);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleOpenReleases = async () => {
    setReleasesOpen(true);
    try {
      const res = await listSiteReleases(siteId);
      setReleases(res.releases ?? []);
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const handleRollback = async (releaseId: string) => {
    setErrorText(null);
    try {
      await rollbackSiteRelease(siteId, releaseId);
      setReleasesOpen(false);
      setFeedback(t("site_workbench.files_rolled_back", { id: releaseId }));
      await loadDir("");
    } catch (err) {
      setErrorText(errorMessage(err));
    }
  };

  const crumbs =
    currentDir && currentDir !== "."
      ? currentDir.split("/").filter((s) => s && s !== ".")
      : [];

  return (
    <div className="space-y-4">
      {errorText && (
        <div className="rounded-md border border-destructive/40 bg-destructive/10 px-4 py-2 text-sm text-destructive">
          {errorText}
        </div>
      )}
      {feedback && (
        <div className="rounded-md border border-emerald-500/40 bg-emerald-500/10 px-4 py-2 text-sm text-emerald-700 dark:text-emerald-300">
          {feedback}
        </div>
      )}

      <Card>
        <CardHeader className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
          <div>
            <CardTitle className="text-base">
              {t("site_workbench.files_title", {
                defaultValue: "站点沙盒文件管理器",
              })}
            </CardTitle>
            <CardDescription className="font-mono text-xs">
              {t("site_workbench.files_summary_line", {
                siteKey,
                count: siteFileCount,
                size: formatBytes(siteTotalBytes),
              })}
            </CardDescription>
          </div>
          <div className="flex flex-wrap gap-2">
            <label className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border bg-background px-3 py-1.5 text-xs font-medium hover:bg-muted">
              <Upload className="h-3.5 w-3.5" />
              {t("site_workbench.files_upload")}
              <input
                type="file"
                multiple
                className="hidden"
                onChange={(e) => {
                  void handleUploadFiles(e.target.files);
                  e.target.value = "";
                }}
              />
            </label>
            <label className="inline-flex cursor-pointer items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90">
              <Archive className="h-3.5 w-3.5" />
              {t("site_workbench.files_zip_deploy")}
              <input
                type="file"
                accept=".zip,application/zip"
                className="hidden"
                onChange={(e) => {
                  void handleZipDeploy(e.target.files?.[0]);
                  e.target.value = "";
                }}
              />
            </label>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setCreateModal("file");
                setCreateName("");
              }}
            >
              <FilePlus2 className="mr-1 h-3.5 w-3.5" />
              {t("site_workbench.files_new_file")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setCreateModal("folder");
                setCreateName("");
              }}
            >
              <FolderPlus className="mr-1 h-3.5 w-3.5" />
              {t("site_workbench.files_new_folder")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => void handleOpenReleases()}
            >
              <History className="mr-1 h-3.5 w-3.5" />
              {t("site_workbench.files_rollback")}
            </Button>
            <a
              href={fsExportZipUrl(siteId)}
              className="inline-flex items-center gap-1 rounded-md border bg-background px-3 py-1.5 text-xs font-medium hover:bg-muted"
            >
              <Download className="h-3.5 w-3.5" />
              {t("site_workbench.files_download_all")}
            </a>
            <Button
              type="button"
              variant={batchMode ? "secondary" : "outline"}
              size="sm"
              onClick={toggleBatchMode}
            >
              <ListChecks className="mr-1 h-3.5 w-3.5" />
              {batchMode
                ? t("console.batch.exit", { defaultValue: "退出批量" })
                : t("console.batch.enter", { defaultValue: "批量选择" })}
            </Button>
            <Button
              variant="ghost"
              size="sm"
              disabled={loading}
              onClick={() => void loadDir(currentDir)}
            >
              <RefreshCw className="h-3.5 w-3.5" />
            </Button>
          </div>
        </CardHeader>

        <CardContent className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted/40 px-3 py-2 text-xs">
            <div className="flex flex-wrap items-center gap-1 font-mono">
              <button
                type="button"
                className="font-semibold hover:underline"
                onClick={() => void loadDir("")}
              >
                {t("site_workbench.files_root")}
              </button>
              {crumbs.map((seg, i) => {
                const sub = crumbs.slice(0, i + 1).join("/");
                return (
                  <span key={sub} className="inline-flex items-center gap-1">
                    <ChevronRight className="h-3.5 w-3.5 text-muted-foreground" />
                    <button
                      type="button"
                      className="hover:underline"
                      onClick={() => void loadDir(sub)}
                    >
                      {seg}
                    </button>
                  </span>
                );
              })}
            </div>

            {batchMode && selectedPaths.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5">
                <Badge variant="secondary">
                  {t("site_workbench.files_selected_count", {
                    count: selectedPaths.length,
                  })}
                </Badge>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setTransferDest(currentDir);
                    setTransferModal("copy");
                  }}
                >
                  <Copy className="mr-1 h-3 w-3" />
                  {t("action.copy")}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setTransferDest(currentDir);
                    setTransferModal("move");
                  }}
                >
                  <FolderInput className="mr-1 h-3 w-3" />
                  {t("site_workbench.files_move")}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setCompressName("archive.zip");
                    setCompressOpen(true);
                  }}
                >
                  <Archive className="mr-1 h-3 w-3" />
                  {t("site_workbench.files_compress")}
                </Button>
                <Button
                  size="sm"
                  variant="destructive"
                  onClick={() => void handleDeletePaths(selectedPaths, true)}
                >
                  <Trash2 className="mr-1 h-3 w-3" />
                  {t("site_workbench.files_batch_delete")}
                </Button>
              </div>
            )}
          </div>

          <Table>
            <TableHeader>
              <TableRow>
                {batchMode && (
                  <TableHead className="w-10">
                    <Checkbox
                      checked={
                        entries.length > 0 &&
                        selectedPaths.length === entries.length
                      }
                      onCheckedChange={(v) =>
                        setSelectedPaths(v ? entries.map((e) => e.path) : [])
                      }
                    />
                  </TableHead>
                )}
                <TableHead>{t("site_workbench.files_col_name")}</TableHead>
                <TableHead>{t("site_workbench.files_col_size")}</TableHead>
                <TableHead>{t("site_workbench.files_col_mtime")}</TableHead>
                <TableHead className="text-right">
                  {t("site_workbench.files_col_actions")}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {entries.length === 0 ? (
                <TableRow>
                  <TableCell
                    colSpan={batchMode ? 5 : 4}
                    className="py-8 text-center text-sm text-muted-foreground"
                  >
                    {t("site_workbench.files_empty")}
                  </TableCell>
                </TableRow>
              ) : (
                entries.map((entry) => {
                  const checked = selectedPaths.includes(entry.path);
                  const isZip = entry.name.toLowerCase().endsWith(".zip");
                  return (
                    <TableRow key={entry.path}>
                      {batchMode && (
                        <TableCell>
                          <Checkbox
                            checked={checked}
                            onCheckedChange={(v) =>
                              setSelectedPaths((prev) =>
                                v
                                  ? [...prev, entry.path]
                                  : prev.filter((p) => p !== entry.path),
                              )
                            }
                          />
                        </TableCell>
                      )}
                      <TableCell>
                        <button
                          type="button"
                          className="inline-flex items-center gap-2 font-mono text-xs hover:underline"
                          onClick={() => void openEntry(entry)}
                        >
                          {entry.is_dir ? (
                            <Folder className="h-4 w-4 text-amber-600" />
                          ) : entry.is_image ? (
                            <ImageIcon className="h-4 w-4 text-emerald-600" />
                          ) : (
                            <FileCode2 className="h-4 w-4 text-muted-foreground" />
                          )}
                          <span>{entry.name}</span>
                        </button>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {entry.is_dir ? "—" : formatBytes(entry.size)}
                      </TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground">
                        {formatH23DateTime(entry.mod_time)}
                      </TableCell>
                      <TableCell className="text-right space-x-1">
                        {(entry.is_text || entry.is_image) && (
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => void openEntry(entry)}
                            title={
                              entry.is_image
                                ? t("site_workbench.files_preview")
                                : t("action.edit")
                            }
                          >
                            <FileCode2 className="h-3.5 w-3.5" />
                          </Button>
                        )}
                        {isZip && !entry.is_dir && (
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() =>
                              void fsExtract(
                                siteId,
                                entry.path,
                                currentDir,
                              ).then(() => loadDir(currentDir))
                            }
                            title={t("site_workbench.files_extract_here")}
                          >
                            <Archive className="h-3.5 w-3.5" />
                          </Button>
                        )}
                        {!entry.is_dir && (
                          <a
                            href={fsDownloadUrl(siteId, entry.path)}
                            className="inline-flex h-8 w-8 items-center justify-center rounded-md hover:bg-muted"
                            title={t("action.download")}
                          >
                            <Download className="h-3.5 w-3.5" />
                          </a>
                        )}
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => {
                            setRenameTarget(entry);
                            setRenameValue(entry.name);
                          }}
                          title={t("site_workbench.files_rename")}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => void handleDeletePaths([entry.path])}
                          title={t("action.delete")}
                        >
                          <Trash2 className="h-3.5 w-3.5 text-destructive" />
                        </Button>
                      </TableCell>
                    </TableRow>
                  );
                })
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      {editorTabs.length > 0 && activeTab && (
        <Card>
          <CardHeader className="pb-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap gap-1">
                {editorTabs.map((tab) => {
                  const isDirty = tab.content !== tab.original;
                  const active = tab.path === activeTab.path;
                  return (
                    <div
                      key={tab.path}
                      className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-mono ${
                        active
                          ? "bg-primary text-primary-foreground"
                          : "bg-muted"
                      }`}
                    >
                      <button
                        type="button"
                        onClick={() => setActiveEditorPath(tab.path)}
                      >
                        {tab.name}
                        {isDirty ? " *" : ""}
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          const next = editorTabs.filter(
                            (x) => x.path !== tab.path,
                          );
                          setEditorTabs(next);
                          if (activeEditorPath === tab.path) {
                            setActiveEditorPath(next[0]?.path ?? null);
                          }
                        }}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </div>
                  );
                })}
              </div>
              <Button
                size="sm"
                disabled={activeTab.saving}
                onClick={() => void saveEditorTab(activeTab.path)}
              >
                <Save className="mr-1.5 h-3.5 w-3.5" />
                {activeTab.saving
                  ? t("state.saving")
                  : t("site_workbench.files_save_shortcut")}
              </Button>
            </div>
          </CardHeader>
          <CardContent>
            <textarea
              className="min-h-80 w-full rounded-md border bg-background p-3 font-mono text-xs leading-relaxed"
              value={activeTab.content}
              onChange={(e) =>
                setEditorTabs((prev) =>
                  prev.map((x) =>
                    x.path === activeTab.path
                      ? { ...x, content: e.target.value }
                      : x,
                  ),
                )
              }
              onKeyDown={(e) => {
                if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
                  e.preventDefault();
                  void saveEditorTab(activeTab.path);
                }
              }}
            />
          </CardContent>
        </Card>
      )}

      {/* Image Preview */}
      <Dialog
        open={Boolean(previewImage)}
        onOpenChange={(v) => !v && setPreviewImage(null)}
      >
        <DialogContent className="max-w-2xl">
          <DialogHeader>
            <DialogTitle className="font-mono text-sm">
              {previewImage?.path}
            </DialogTitle>
          </DialogHeader>
          {previewImage && (
            <div className="flex justify-center rounded-md border bg-muted/30 p-4">
              <img
                src={previewImage.dataUrl}
                alt={previewImage.path}
                className="max-h-[65vh] object-contain"
              />
            </div>
          )}
        </DialogContent>
      </Dialog>

      {/* New File / Folder */}
      <Dialog
        open={Boolean(createModal)}
        onOpenChange={(v) => !v && setCreateModal(null)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {createModal === "folder"
                ? t("site_workbench.files_new_folder")
                : t("site_workbench.files_new_file")}
            </DialogTitle>
          </DialogHeader>
          <Input
            value={createName}
            onChange={(e) => setCreateName(e.target.value)}
            placeholder={createModal === "folder" ? "assets" : "robots.txt"}
          />
          <DialogFooter>
            <Button variant="outline" onClick={() => setCreateModal(null)}>
              {t("action.cancel")}
            </Button>
            <Button onClick={() => void handleCreate()}>
              {t("action.confirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Rename */}
      <Dialog
        open={Boolean(renameTarget)}
        onOpenChange={(v) => !v && setRenameTarget(null)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("site_workbench.files_rename_title", {
                name: renameTarget?.name ?? "",
              })}
            </DialogTitle>
          </DialogHeader>
          <Input
            value={renameValue}
            onChange={(e) => setRenameValue(e.target.value)}
          />
          <DialogFooter>
            <Button variant="outline" onClick={() => setRenameTarget(null)}>
              {t("action.cancel")}
            </Button>
            <Button onClick={() => void handleRename()}>
              {t("action.confirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Copy / Move */}
      <Dialog
        open={Boolean(transferModal)}
        onOpenChange={(v) => !v && setTransferModal(null)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {transferModal === "copy"
                ? t("site_workbench.files_copy_to_title")
                : t("site_workbench.files_move_to_title")}
            </DialogTitle>
          </DialogHeader>
          <Input
            value={transferDest}
            onChange={(e) => setTransferDest(e.target.value)}
            placeholder={t("site_workbench.files_dest_ph")}
          />
          <DialogFooter>
            <Button variant="outline" onClick={() => setTransferModal(null)}>
              {t("action.cancel")}
            </Button>
            <Button onClick={() => void handleTransfer()}>
              {t("action.confirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Compress */}
      <Dialog open={compressOpen} onOpenChange={setCompressOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("site_workbench.files_compress_title")}
            </DialogTitle>
          </DialogHeader>
          <Input
            value={compressName}
            onChange={(e) => setCompressName(e.target.value)}
            placeholder="archive.zip"
          />
          <DialogFooter>
            <Button variant="outline" onClick={() => setCompressOpen(false)}>
              {t("action.cancel")}
            </Button>
            <Button onClick={() => void handleCompress()}>
              {t("site_workbench.files_compress_start")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Release History Rollback */}
      <Dialog open={releasesOpen} onOpenChange={setReleasesOpen}>
        <DialogContent className="max-w-xl">
          <DialogHeader>
            <DialogTitle>
              {t("site_workbench.files_releases_title")}
            </DialogTitle>
          </DialogHeader>
          {releases.length === 0 ? (
            <div className="py-6 text-center text-sm text-muted-foreground">
              {t("site_workbench.files_releases_empty")}
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("site_workbench.files_release_id")}</TableHead>
                  <TableHead>
                    {t("site_workbench.files_release_time")}
                  </TableHead>
                  <TableHead>
                    {t("site_workbench.files_release_size")}
                  </TableHead>
                  <TableHead className="text-right">
                    {t("site_workbench.files_col_actions")}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {releases.map((rel) => (
                  <TableRow key={rel.id}>
                    <TableCell className="font-mono text-xs">
                      {rel.id}
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {formatH23DateTime(rel.created_at)}
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {rel.file_count} · {formatBytes(rel.total_bytes)}
                    </TableCell>
                    <TableCell className="text-right">
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => void handleRollback(rel.id)}
                      >
                        <RotateCcw className="mr-1 h-3.5 w-3.5" />
                        {t("site_workbench.files_rollback_btn")}
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </DialogContent>
      </Dialog>
    </div>
  );
}
