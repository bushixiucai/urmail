import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import { useBuiltinAccess } from "../builtin-access";
import {
  memo,
  useCallback,
  useDeferredValue,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { NotesAppDataProvider } from "@urmail/sdk";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  CheckSquare,
  ChevronLeft,
  Columns,
  Eye,
  FileText,
  FolderPlus,
  History,
  ImagePlus,
  Mail,
  MessageSquare,
  Pencil,
  Plus,
  RotateCcw,
  Save,
  Send,
  Trash2,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { useToast } from "@/components/ui/toast";
import { getMailboxAddress } from "@/features/webmail/mailbox-api";
import { listTasks } from "@/features/workspace/tasks/api";
import {
  vellumNavItem,
  vellumNavItemActive,
  vellumTag,
} from "@/features/workspace/components/vellum";
import { cn } from "@/lib/utils";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { formatH23Date } from "@/lib/format-h23";
import { workspaceKeys } from "@/lib/query/workspace-keys";
import {
  createNote,
  createNoteComment,
  createNoteSpace,
  deleteNote,
  deleteNoteComment,
  deleteNoteSpace,
  listNoteComments,
  listNoteRevisions,
  listNoteSpaces,
  listNotes,
  restoreNoteRevision,
  updateNote,
  updateNoteSpace,
  uploadNoteAttachment,
} from "./api";
import { MarkdownPreview } from "./markdown-preview";
import type {
  LinkedMessageRef,
  NoteComment,
  NoteRevision,
  NoteSpace,
  NoteSpaceVisibility,
  WorkspaceNote,
} from "./types";

const BTN_PRIMARY =
  "h-8 gap-1.5 rounded-lg bg-[var(--um-cta)] px-3 text-xs font-medium text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]";
const BTN_SECONDARY =
  "h-8 gap-1.5 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]";
const BTN_GHOST =
  "h-8 gap-1.5 rounded-lg px-2.5 text-xs font-medium text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]";
const BTN_GHOST_ACTIVE = "bg-[var(--um-nav-active)] text-[var(--um-ink)]";
const ICON_GHOST =
  "h-8 w-8 rounded-lg text-[var(--um-ink-muted)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]";
const SEGMENT_BASE =
  "h-7 gap-1.5 rounded-full px-2.5 text-xs font-medium text-[var(--um-ink-secondary)] hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]";
const SEGMENT_ACTIVE =
  "bg-[var(--um-nav-active)] font-semibold text-[var(--um-ink)] hover:bg-[var(--um-nav-active)]";
const FIELD =
  "rounded-lg border-[var(--um-border-strong)] bg-[var(--um-ground)] text-[13px] text-[var(--um-ink)] shadow-none placeholder:text-[var(--um-ink-muted)] focus-visible:ring-[var(--brand-primary)]";
const LABEL = "text-xs font-medium text-[var(--um-ink-secondary)]";
const SELECT_CONTENT =
  "border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink)]";
const DIALOG_CONTENT =
  "rounded-xl border-[var(--um-border)] bg-[var(--um-surface)] text-[var(--um-ink)] shadow-[var(--um-shadow-card)] sm:max-w-md sm:rounded-xl";
const DIALOG_TITLE =
  "text-[17px] font-semibold leading-snug tracking-[-0.015em] text-[var(--um-ink)]";
const DIALOG_DESC = "text-[13px] text-[var(--um-ink-muted)]";

const PREVIEW_DEFER_MIN_CHARS = 8000;
/** 笔记数超过该值才对屏外条目启用 content-visibility。 */
const NOTE_LIST_SKIP_OFFSCREEN_MIN = 60;

type EditorMode = "split" | "edit" | "preview";
type SidePanel = "none" | "revisions" | "comments";

interface NoteListItemProps {
  note: WorkspaceNote;
  active: boolean;
  untitledLabel: string;
  onSelect: (note: WorkspaceNote) => void;
  /** 长列表时屏外条目跳过样式 / 布局 / 绘制（小列表保持像素级不变）。 */
  skipOffscreen: boolean;
}

/** 笔记列表项：memo 化，编辑正文 / 标题时不会重渲染几百个条目。 */
const NoteListItem = memo(function NoteListItem({
  note,
  active,
  untitledLabel,
  onSelect,
  skipOffscreen,
}: NoteListItemProps) {
  return (
    <button
      type="button"
      data-testid={`note-item-${note.id}`}
      aria-current={active ? "true" : undefined}
      onClick={() => onSelect(note)}
      className={cn(
        "flex w-full flex-col gap-0.5 rounded-lg border px-3 py-2.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]",
        active
          ? "border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]"
          : "border-transparent hover:bg-[var(--um-row-hover)]",
        skipOffscreen &&
          "[contain-intrinsic-size:auto_62px] [content-visibility:auto]",
      )}
    >
      <span
        className={cn(
          "truncate text-[13.5px] text-[var(--um-ink)]",
          active ? "font-semibold" : "font-medium",
        )}
      >
        {note.title || untitledLabel}
      </span>
      <span className="truncate text-[11.5px] tabular-nums text-[var(--um-ink-muted)]">
        {formatH23Date(note.updated_at)}
      </span>
    </button>
  );
});

function NotesPageDefault() {
  const builtinAccess = useBuiltinAccess();
  const { t } = useTranslation();
  const { toast } = useToast();
  const formatApiError = useApiErrorMessage();
  const toastRef = useRef(toast);
  toastRef.current = toast;
  const formatApiErrorRef = useRef(formatApiError);
  formatApiErrorRef.current = formatApiError;

  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();
  const mailboxScope = (getMailboxAddress() || "").toLowerCase();

  const [selectedSpaceId, setSelectedSpaceId] = useState<number | null>(null);
  const [selectedNoteId, setSelectedNoteId] = useState<number | null>(null);

  const spacesQueryKey = useMemo(
    () => workspaceKeys.noteSpaces(mailboxScope),
    [mailboxScope],
  );
  const spacesQuery = useQuery({
    queryKey: spacesQueryKey,
    queryFn: () => listNoteSpaces(),
  });
  const spaces = useMemo(() => spacesQuery.data ?? [], [spacesQuery.data]);
  const loadingSpaces = spacesQuery.isLoading;

  const notesQueryKey = useMemo(
    () => workspaceKeys.notesBySpace(mailboxScope, selectedSpaceId ?? 0),
    [mailboxScope, selectedSpaceId],
  );
  const notesQuery = useQuery({
    queryKey: notesQueryKey,
    queryFn: () => listNotes(selectedSpaceId!),
    enabled: selectedSpaceId != null,
  });
  const notes = useMemo(() => notesQuery.data ?? [], [notesQuery.data]);
  const loadingNotes = selectedSpaceId != null && notesQuery.isLoading;

  useEffect(() => {
    if (spacesQuery.isError && spacesQuery.error) {
      toastRef.current({
        variant: "destructive",
        title: formatApiErrorRef.current(spacesQuery.error),
      });
    }
  }, [spacesQuery.isError, spacesQuery.error]);

  useEffect(() => {
    if (notesQuery.isError && notesQuery.error) {
      toastRef.current({
        variant: "destructive",
        title: formatApiErrorRef.current(notesQuery.error),
      });
    }
  }, [notesQuery.isError, notesQuery.error]);

  const [creatingNote, setCreatingNote] = useState(false);
  const [savingNote, setSavingNote] = useState(false);
  const [uploadingImage, setUploadingImage] = useState(false);

  // Draft state for selected note
  const [draftTitle, setDraftTitle] = useState("");
  const [draftContent, setDraftContent] = useState("");
  // 预览解析可能很重（长笔记）：用低优先级值，保证打字时输入框先响应。
  const deferredDraftContent = useDeferredValue(draftContent);
  const deferredNoteId = useDeferredValue(selectedNoteId);
  // 仅在同一篇长笔记里连续输入时才延后预览；切换笔记 / 短笔记始终同步。
  const previewContent =
    draftContent.length > PREVIEW_DEFER_MIN_CHARS &&
    deferredNoteId === selectedNoteId
      ? deferredDraftContent
      : draftContent;
  const [draftTaskIds, setDraftTaskIds] = useState<number[]>([]);
  const [draftMessageRefs, setDraftMessageRefs] = useState<LinkedMessageRef[]>(
    [],
  );
  const [editorMode, setEditorMode] = useState<EditorMode>(() =>
    typeof window !== "undefined" && window.innerWidth < 768 ? "edit" : "split",
  );
  const [sidePanel, setSidePanel] = useState<SidePanel>("none");
  // Narrow screens (<768px): list column and editor column swap as one column.
  const [mobileDetailOpen, setMobileDetailOpen] = useState(false);

  // Link inputs
  const [linkTaskInput, setLinkTaskInput] = useState("");
  const [showLinkTaskInput, setShowLinkTaskInput] = useState(false);
  const [linkEmailSubject, setLinkEmailSubject] = useState("");
  const [showLinkEmailInput, setShowLinkEmailInput] = useState(false);

  // Revisions & Comments
  const [revisions, setRevisions] = useState<NoteRevision[]>([]);
  const [loadingRevisions, setLoadingRevisions] = useState(false);
  const [comments, setComments] = useState<NoteComment[]>([]);
  const [loadingComments, setLoadingComments] = useState(false);
  const [commentBody, setCommentBody] = useState("");

  // Create Space dialog
  const [spaceDialogOpen, setSpaceDialogOpen] = useState(false);
  const [newSpaceName, setNewSpaceName] = useState("");
  const [newSpaceVisibility, setNewSpaceVisibility] =
    useState<NoteSpaceVisibility>("personal");

  // Rename / Delete Space state
  const [renameSpaceTarget, setRenameSpaceTarget] = useState<NoteSpace | null>(
    null,
  );
  const [renameSpaceName, setRenameSpaceName] = useState("");
  const [deleteSpaceTarget, setDeleteSpaceTarget] = useState<NoteSpace | null>(
    null,
  );
  const [deleteNoteTarget, setDeleteNoteTarget] =
    useState<WorkspaceNote | null>(null);
  const [deleteCommentTarget, setDeleteCommentTarget] =
    useState<NoteComment | null>(null);
  const [pendingSwitch, setPendingSwitch] = useState<
    | { type: "note"; note: WorkspaceNote }
    | { type: "space"; spaceId: number }
    | null
  >(null);

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const deepLinkSpaceConsumedRef = useRef(false);
  const deepLinkNoteConsumedRef = useRef(false);
  const newNoteParamConsumedRef = useRef(false);

  const selectedNote = useMemo(
    () => notes.find((n) => n.id === selectedNoteId) ?? null,
    [notes, selectedNoteId],
  );

  const isDirty = useMemo(() => {
    if (!selectedNote) return false;
    return (
      draftTitle !== selectedNote.title ||
      draftContent !== selectedNote.content_md ||
      JSON.stringify(draftTaskIds) !==
        JSON.stringify(selectedNote.linked_task_ids ?? []) ||
      JSON.stringify(draftMessageRefs) !==
        JSON.stringify(selectedNote.linked_message_refs ?? [])
    );
  }, [selectedNote, draftTitle, draftContent, draftTaskIds, draftMessageRefs]);

  const tasksQuery = useQuery({
    queryKey: workspaceKeys.tasks(mailboxScope),
    queryFn: () => listTasks(),
    enabled: builtinAccess.tasks && showLinkTaskInput,
  });

  const filteredAvailableTasks = useMemo(() => {
    const all = tasksQuery.data ?? [];
    const q = linkTaskInput.trim().toLowerCase();
    return all
      .filter((task) => !draftTaskIds.includes(task.id))
      .filter((task) => {
        if (!q) return true;
        return (
          String(task.id).includes(q) || task.title.toLowerCase().includes(q)
        );
      })
      .slice(0, 8);
  }, [tasksQuery.data, draftTaskIds, linkTaskInput]);

  const syncDraftFromNote = useCallback((note: WorkspaceNote | null) => {
    if (!note) {
      setDraftTitle("");
      setDraftContent("");
      setDraftTaskIds([]);
      setDraftMessageRefs([]);
      return;
    }
    setDraftTitle(note.title);
    setDraftContent(note.content_md);
    setDraftTaskIds(note.linked_task_ids ?? []);
    setDraftMessageRefs(note.linked_message_refs ?? []);
  }, []);

  useEffect(() => {
    if (loadingSpaces) return;
    const spaceParam = searchParams.get("space")?.trim() || "";
    const targetSpaceId =
      !deepLinkSpaceConsumedRef.current && /^\d+$/.test(spaceParam)
        ? Number(spaceParam)
        : null;
    if (targetSpaceId && spaces.some((s) => s.id === targetSpaceId)) {
      deepLinkSpaceConsumedRef.current = true;
      setSelectedSpaceId(targetSpaceId);
      return;
    }
    setSelectedSpaceId((prev) => {
      if (prev && spaces.some((s) => s.id === prev)) return prev;
      return spaces[0]?.id ?? null;
    });
  }, [spaces, loadingSpaces, searchParams]);

  useEffect(() => {
    if (selectedSpaceId == null) {
      setSelectedNoteId(null);
      syncDraftFromNote(null);
      return;
    }
    if (notesQuery.isLoading) return;
    const noteParam = searchParams.get("note")?.trim() || "";
    const targetNoteId =
      !deepLinkNoteConsumedRef.current && /^\d+$/.test(noteParam)
        ? Number(noteParam)
        : null;
    if (targetNoteId) {
      const matched = notes.find((n) => n.id === targetNoteId);
      if (matched) {
        deepLinkNoteConsumedRef.current = true;
        setMobileDetailOpen(true);
        setSelectedNoteId(matched.id);
        syncDraftFromNote(matched);
        return;
      }
    }
    const existing = notes.find((n) => n.id === selectedNoteId);
    if (existing) {
      syncDraftFromNote(existing);
      return;
    }
    const first = notes[0] ?? null;
    setSelectedNoteId(first?.id ?? null);
    syncDraftFromNote(first);
  }, [
    selectedSpaceId,
    notes,
    notesQuery.isLoading,
    selectedNoteId,
    searchParams,
    syncDraftFromNote,
  ]);

  const applySelectNote = useCallback(
    (note: WorkspaceNote) => {
      setSelectedNoteId(note.id);
      syncDraftFromNote(note);
      setMobileDetailOpen(true);
    },
    [syncDraftFromNote],
  );

  const handleSelectNote = (note: WorkspaceNote) => {
    if (note.id === selectedNoteId) {
      setMobileDetailOpen(true);
      return;
    }
    if (isDirty) {
      setPendingSwitch({ type: "note", note });
      return;
    }
    applySelectNote(note);
  };

  const handleSelectNoteRef = useRef(handleSelectNote);
  handleSelectNoteRef.current = handleSelectNote;
  const onSelectNoteFromList = useCallback(
    (note: WorkspaceNote) => handleSelectNoteRef.current(note),
    [],
  );
  const untitledLabel = t("workspace.notes.untitled");

  const handleSelectSpace = (spaceId: number) => {
    if (spaceId === selectedSpaceId) return;
    if (isDirty) {
      setPendingSwitch({ type: "space", spaceId });
      return;
    }
    setSelectedSpaceId(spaceId);
  };

  const handleConfirmDiscardSwitch = () => {
    const target = pendingSwitch;
    setPendingSwitch(null);
    if (!target) return;
    if (target.type === "note") {
      applySelectNote(target.note);
    } else {
      setSelectedSpaceId(target.spaceId);
    }
  };

  const loadRevisions = useCallback(async (noteId: number) => {
    setLoadingRevisions(true);
    try {
      const data = await listNoteRevisions(noteId);
      setRevisions(data);
    } catch (err) {
      toastRef.current({
        variant: "destructive",
        title: formatApiErrorRef.current(err),
      });
    } finally {
      setLoadingRevisions(false);
    }
  }, []);

  const loadComments = useCallback(async (noteId: number) => {
    setLoadingComments(true);
    try {
      const data = await listNoteComments(noteId);
      setComments(data);
    } catch (err) {
      toastRef.current({
        variant: "destructive",
        title: formatApiErrorRef.current(err),
      });
    } finally {
      setLoadingComments(false);
    }
  }, []);

  useEffect(() => {
    if (!selectedNoteId) {
      setRevisions([]);
      setComments([]);
      return;
    }
    if (sidePanel === "revisions") {
      void loadRevisions(selectedNoteId);
    } else if (sidePanel === "comments") {
      void loadComments(selectedNoteId);
    }
  }, [selectedNoteId, sidePanel, loadRevisions, loadComments]);

  const handleCreateSpace = async (e: React.FormEvent) => {
    e.preventDefault();
    const name = newSpaceName.trim();
    if (!name) return;
    try {
      const created = await createNoteSpace({
        name,
        visibility: newSpaceVisibility,
      });
      queryClient.setQueryData<NoteSpace[]>(spacesQueryKey, (prev = []) => [
        ...prev,
        created,
      ]);
      void queryClient.invalidateQueries({ queryKey: spacesQueryKey });
      setSelectedSpaceId(created.id);
      setNewSpaceName("");
      setSpaceDialogOpen(false);
      toast({
        variant: "success",
        title: t("workspace.notes.toast.space_created"),
      });
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    }
  };

  const handleRenameSpace = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!renameSpaceTarget) return;
    const name = renameSpaceName.trim();
    if (!name) return;
    try {
      const updated = await updateNoteSpace(renameSpaceTarget.id, { name });
      queryClient.setQueryData<NoteSpace[]>(spacesQueryKey, (prev = []) =>
        prev.map((sp) => (sp.id === updated.id ? updated : sp)),
      );
      void queryClient.invalidateQueries({ queryKey: spacesQueryKey });
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.recentNotes(mailboxScope),
      });
      setRenameSpaceTarget(null);
      setRenameSpaceName("");
      toast({
        variant: "success",
        title: t("workspace.notes.toast.space_renamed"),
      });
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    }
  };

  const handleDeleteSpace = async () => {
    if (!deleteSpaceTarget) return;
    const targetId = deleteSpaceTarget.id;
    try {
      await deleteNoteSpace(targetId);
      const remaining = spaces.filter((sp) => sp.id !== targetId);
      queryClient.setQueryData<NoteSpace[]>(spacesQueryKey, remaining);
      void queryClient.invalidateQueries({ queryKey: spacesQueryKey });
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.recentNotes(mailboxScope),
      });
      if (selectedSpaceId === targetId) {
        setSelectedSpaceId(remaining[0]?.id ?? null);
      }
      setDeleteSpaceTarget(null);
      toast({
        variant: "success",
        title: t("workspace.notes.toast.space_deleted"),
      });
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    }
  };

  const handleCreateNote = useCallback(async () => {
    if (!selectedSpaceId || creatingNote) return;
    setCreatingNote(true);
    try {
      const created = await createNote({
        space_id: selectedSpaceId,
        title: t("workspace.notes.untitled"),
        content_md: "",
      });
      queryClient.setQueryData<WorkspaceNote[]>(
        workspaceKeys.notesBySpace(mailboxScope, selectedSpaceId),
        (prev = []) => [created, ...prev],
      );
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.notesBySpace(mailboxScope, selectedSpaceId),
      });
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.recentNotes(mailboxScope),
      });
      setSelectedNoteId(created.id);
      syncDraftFromNote(created);
      setMobileDetailOpen(true);
      toast({
        variant: "success",
        title: t("workspace.notes.toast.note_created"),
      });
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    } finally {
      setCreatingNote(false);
    }
  }, [
    selectedSpaceId,
    creatingNote,
    t,
    queryClient,
    mailboxScope,
    syncDraftFromNote,
    toast,
    formatApiError,
  ]);

  useEffect(() => {
    if (
      newNoteParamConsumedRef.current ||
      loadingSpaces ||
      selectedSpaceId == null ||
      searchParams.get("new") !== "1"
    ) {
      return;
    }
    newNoteParamConsumedRef.current = true;
    const next = new URLSearchParams(searchParams);
    next.delete("new");
    setSearchParams(next, { replace: true });
    void handleCreateNote();
  }, [
    loadingSpaces,
    selectedSpaceId,
    searchParams,
    setSearchParams,
    handleCreateNote,
  ]);

  const handleSaveNote = useCallback(async () => {
    if (!selectedNote || savingNote) return;
    setSavingNote(true);
    try {
      const updated = await updateNote(selectedNote.id, {
        title: draftTitle.trim() || t("workspace.notes.untitled"),
        content_md: draftContent,
        linked_task_ids: draftTaskIds,
        linked_message_refs: draftMessageRefs,
      });
      queryClient.setQueryData<WorkspaceNote[]>(notesQueryKey, (prev = []) =>
        prev.map((item) => (item.id === updated.id ? updated : item)),
      );
      void queryClient.invalidateQueries({ queryKey: notesQueryKey });
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.recentNotes(mailboxScope),
      });
      syncDraftFromNote(updated);
      if (sidePanel === "revisions") {
        void loadRevisions(updated.id);
      }
      toast({
        variant: "success",
        title: t("workspace.notes.toast.note_saved"),
      });
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    } finally {
      setSavingNote(false);
    }
  }, [
    selectedNote,
    savingNote,
    draftTitle,
    draftContent,
    draftTaskIds,
    draftMessageRefs,
    t,
    queryClient,
    notesQueryKey,
    mailboxScope,
    syncDraftFromNote,
    sidePanel,
    loadRevisions,
    toast,
    formatApiError,
  ]);

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
        if (!selectedNote) return;
        e.preventDefault();
        void handleSaveNote();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [selectedNote, handleSaveNote]);

  const handleDeleteNote = async () => {
    const target = deleteNoteTarget;
    if (!target) return;
    try {
      await deleteNote(target.id);
      const remaining = notes.filter((n) => n.id !== target.id);
      queryClient.setQueryData<WorkspaceNote[]>(notesQueryKey, remaining);
      void queryClient.invalidateQueries({ queryKey: notesQueryKey });
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.recentNotes(mailboxScope),
      });
      setDeleteNoteTarget(null);
      const next = remaining[0] ?? null;
      setSelectedNoteId(next?.id ?? null);
      syncDraftFromNote(next);
      toast({
        variant: "success",
        title: t("workspace.notes.toast.note_deleted"),
      });
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    }
  };

  const handleUploadImage = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file || !selectedNote) return;
    setUploadingImage(true);
    try {
      const { markdown } = await uploadNoteAttachment(selectedNote.id, file);
      const el = textareaRef.current;
      if (el && typeof el.selectionStart === "number") {
        const start = el.selectionStart;
        const end = el.selectionEnd;
        const nextContent = `${draftContent.slice(0, start)}${markdown}${draftContent.slice(end)}`;
        setDraftContent(nextContent);
      } else {
        setDraftContent((prev) => (prev ? `${prev}\n${markdown}` : markdown));
      }
      toast({
        variant: "success",
        title: t("workspace.notes.toast.image_uploaded"),
      });
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    } finally {
      setUploadingImage(false);
    }
  };

  const handleRestoreRevision = async (revisionId: number) => {
    if (!selectedNote) return;
    try {
      const restored = await restoreNoteRevision(selectedNote.id, revisionId);
      queryClient.setQueryData<WorkspaceNote[]>(notesQueryKey, (prev = []) =>
        prev.map((item) => (item.id === restored.id ? restored : item)),
      );
      void queryClient.invalidateQueries({ queryKey: notesQueryKey });
      void queryClient.invalidateQueries({
        queryKey: workspaceKeys.recentNotes(mailboxScope),
      });
      syncDraftFromNote(restored);
      void loadRevisions(selectedNote.id);
      toast({
        variant: "success",
        title: t("workspace.notes.toast.revision_restored"),
      });
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    }
  };

  const handleAddComment = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedNote) return;
    const body = commentBody.trim();
    if (!body) return;
    try {
      const created = await createNoteComment(selectedNote.id, body);
      setComments((prev) => [...prev, created]);
      setCommentBody("");
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    }
  };

  const handleDeleteComment = async () => {
    const target = deleteCommentTarget;
    if (!selectedNote || !target) return;
    try {
      await deleteNoteComment(selectedNote.id, target.id);
      setComments((prev) => prev.filter((c) => c.id !== target.id));
      setDeleteCommentTarget(null);
    } catch (err) {
      toast({ variant: "destructive", title: formatApiError(err) });
    }
  };

  const handleAddLinkedTask = (taskIdOverride?: number) => {
    const num = taskIdOverride ?? Number(linkTaskInput.trim());
    if (!Number.isInteger(num) || num <= 0) return;
    if (!draftTaskIds.includes(num)) {
      setDraftTaskIds((prev) => [...prev, num]);
    }
    setLinkTaskInput("");
    setShowLinkTaskInput(false);
  };

  const handleAddLinkedEmail = () => {
    const subject = linkEmailSubject.trim();
    if (!subject) return;
    setDraftMessageRefs((prev) => [...prev, { subject }]);
    setLinkEmailSubject("");
    setShowLinkEmailInput(false);
  };

  const columnCls =
    editorMode === "split"
      ? "w-full px-6"
      : "mx-auto w-full max-w-[68ch] px-5 md:px-6";

  const sidebarBody = (
    <>
      <div className="flex items-center justify-between px-4 pb-1.5 pt-4">
        <span className="text-xs font-medium tracking-[0.02em] text-[var(--um-ink-muted)]">
          {t("workspace.notes.spaces_title")}
        </span>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          data-testid="notes-new-space-btn"
          onClick={() => setSpaceDialogOpen(true)}
          className={cn(BTN_GHOST, "h-7 px-2")}
        >
          <FolderPlus className="h-3.5 w-3.5" />
          {t("workspace.notes.action.new_space")}
        </Button>
      </div>

      <div
        data-testid="notes-spaces-list"
        className="max-h-48 space-y-0.5 overflow-auto border-b border-[var(--um-border)] px-2 pb-3"
      >
        {loadingSpaces ? (
          <p className="px-2 py-1 text-xs text-[var(--um-ink-muted)]">
            {t("workspace.notes.loading_spaces")}
          </p>
        ) : spaces.length === 0 ? (
          <p className="px-2 py-1 text-xs text-[var(--um-ink-muted)]">
            {t("workspace.notes.empty_spaces")}
          </p>
        ) : (
          spaces.map((space) => {
            const active = space.id === selectedSpaceId;
            return (
              <div
                key={space.id}
                className={cn(
                  vellumNavItem,
                  "group gap-1 py-1 pr-1",
                  active && vellumNavItemActive,
                )}
              >
                <button
                  type="button"
                  data-testid={`note-space-item-${space.id}`}
                  onClick={() => handleSelectSpace(space.id)}
                  className="flex min-w-0 flex-1 items-center justify-between gap-2 rounded-md py-0.5 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)]"
                >
                  <span className="truncate">{space.name}</span>
                  <span className={cn(vellumTag, "shrink-0 text-[10px]")}>
                    {t(`workspace.notes.visibility.${space.visibility}`)}
                  </span>
                </button>
                <button
                  type="button"
                  data-testid={`note-space-rename-${space.id}`}
                  aria-label={t("workspace.notes.action.rename_space")}
                  title={t("workspace.notes.action.rename_space")}
                  onClick={(e) => {
                    e.stopPropagation();
                    setRenameSpaceTarget(space);
                    setRenameSpaceName(space.name);
                  }}
                  className="shrink-0 rounded-md p-1.5 text-[var(--um-ink-muted)] opacity-100 transition-opacity hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)] focus:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)] md:opacity-0 md:group-hover:opacity-100"
                >
                  <Pencil className="h-3 w-3" />
                </button>
                <button
                  type="button"
                  data-testid={`note-space-delete-${space.id}`}
                  aria-label={t("workspace.notes.action.delete_space")}
                  title={t("workspace.notes.action.delete_space")}
                  onClick={(e) => {
                    e.stopPropagation();
                    setDeleteSpaceTarget(space);
                  }}
                  className="shrink-0 rounded-md p-1.5 text-[var(--um-ink-muted)] opacity-100 transition-opacity hover:bg-[var(--um-row-hover)] hover:text-[var(--um-danger-strong)] focus:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand-primary)] md:opacity-0 md:group-hover:opacity-100"
                >
                  <Trash2 className="h-3 w-3" />
                </button>
              </div>
            );
          })
        )}
      </div>

      <div className="flex items-center justify-between px-4 pb-1.5 pt-3.5">
        <span className="text-xs font-medium tracking-[0.02em] text-[var(--um-ink-muted)]">
          {t("workspace.notes.notes_list_title")}
        </span>
        <Button
          type="button"
          size="sm"
          data-testid="notes-new-note-btn"
          disabled={!selectedSpaceId || creatingNote}
          onClick={() => void handleCreateNote()}
          className={cn(BTN_PRIMARY, "h-7 px-2.5")}
        >
          <Plus className="h-3.5 w-3.5" />
          {t("workspace.notes.action.new_note")}
        </Button>
      </div>

      <div
        data-testid="notes-list"
        className="flex-1 space-y-1 overflow-auto px-2 pb-4 pt-1"
      >
        {loadingNotes ? (
          <p className="px-2 py-2 text-xs text-[var(--um-ink-muted)]">
            {t("workspace.notes.loading_notes")}
          </p>
        ) : notes.length === 0 ? (
          <p className="px-2 py-2 text-xs text-[var(--um-ink-muted)]">
            {t("workspace.notes.empty_notes")}
          </p>
        ) : (
          notes.map((note) => (
            <NoteListItem
              key={note.id}
              note={note}
              active={note.id === selectedNoteId}
              untitledLabel={untitledLabel}
              onSelect={onSelectNoteFromList}
              skipOffscreen={notes.length > NOTE_LIST_SKIP_OFFSCREEN_MIN}
            />
          ))
        )}
      </div>
    </>
  );

  return (
    <NotesAppDataProvider
      notesList={{
        spaces,
        notes,
        activeSpaceId: selectedSpaceId,
        isLoading: loadingNotes,
        selectNote: (id) => setSelectedNoteId(id),
        refresh: () =>
          void queryClient.invalidateQueries({ queryKey: notesQueryKey }),
      }}
      noteEditor={{
        note: selectedNote,
        title: draftTitle,
        content: draftContent,
        isDirty,
        isSaving: savingNote,
        setTitle: setDraftTitle,
        setContent: setDraftContent,
        insertText: (snippet) =>
          setDraftContent((prev) => (prev ? `${prev}\n${snippet}` : snippet)),
        save: handleSaveNote,
      }}
    >
      <div
        data-testid="workspace-notes-page"
        className="relative flex h-full min-h-0 flex-1 flex-col overflow-hidden bg-[var(--um-ground)] text-[var(--um-ink)]"
      >
        <header
          data-testid="notes-page-header"
          className={cn(
            "shrink-0 items-center justify-between gap-2 border-b border-[var(--um-border)] px-4 py-3 md:flex md:px-6",
            mobileDetailOpen ? "hidden" : "flex",
          )}
        >
          <h1 className="truncate text-xl font-semibold leading-tight tracking-[-0.025em] text-[var(--um-ink)]">
            {t("workspace.nav.notes")}
          </h1>
        </header>

        <div className="relative flex min-h-0 flex-1 overflow-hidden">
          {/* Notes column: spaces + note list (single column on mobile) */}
          <aside
            data-testid="notes-sidebar"
            className={cn(
              "min-h-0 w-full shrink-0 flex-col bg-[var(--um-ground)] md:flex md:w-72 md:border-r md:border-[var(--um-border)]",
              mobileDetailOpen ? "hidden" : "flex",
            )}
          >
            {sidebarBody}
          </aside>

          {/* Paper editor pane (detail on mobile) */}
          <div
            className={cn(
              "min-w-0 flex-1 flex-col overflow-hidden bg-[var(--um-surface)] md:flex",
              mobileDetailOpen ? "flex" : "hidden",
            )}
          >
            {!selectedNote ? (
              <div className="flex flex-1 flex-col items-center justify-center gap-4 p-6 text-center">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => setMobileDetailOpen(false)}
                  className={cn(BTN_SECONDARY, "md:hidden")}
                >
                  <ChevronLeft className="h-4 w-4" />
                  {t("workspace.notes.spaces_title")}
                </Button>
                <div className="flex max-w-sm flex-col items-center">
                  <FileText
                    className="mb-3 h-5 w-5 text-[var(--um-ink-muted)]"
                    strokeWidth={1.5}
                  />
                  <h3 className="text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
                    {t("workspace.notes.empty_selection_title")}
                  </h3>
                  <p className="mt-1.5 text-[13px] leading-relaxed text-[var(--um-ink-muted)]">
                    {t("workspace.notes.empty_selection_desc")}
                  </p>
                  {selectedSpaceId ? (
                    <Button
                      type="button"
                      size="sm"
                      disabled={creatingNote}
                      onClick={() => void handleCreateNote()}
                      className={cn(BTN_PRIMARY, "mt-5")}
                    >
                      <Plus className="h-4 w-4" />
                      {t("workspace.notes.action.new_note")}
                    </Button>
                  ) : null}
                </div>
              </div>
            ) : (
              <>
                {/* Toolbar: single row, ghost */}
                <div className="flex shrink-0 items-center gap-1 overflow-x-auto whitespace-nowrap border-b border-[var(--um-border)] px-3 py-2 md:px-4">
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    aria-label={t("workspace.notes.spaces_title")}
                    onClick={() => setMobileDetailOpen(false)}
                    className={cn(ICON_GHOST, "shrink-0 md:hidden")}
                  >
                    <ChevronLeft className="h-4 w-4" />
                  </Button>

                  <div className="inline-flex shrink-0 rounded-full border border-[var(--um-border-strong)] bg-[var(--um-surface)] p-0.5">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      aria-pressed={editorMode === "edit"}
                      data-testid="notes-mode-edit"
                      onClick={() => setEditorMode("edit")}
                      className={cn(
                        SEGMENT_BASE,
                        editorMode === "edit" && SEGMENT_ACTIVE,
                      )}
                    >
                      <Pencil className="h-3 w-3" />
                      <span className="hidden sm:inline">
                        {t("workspace.notes.mode.edit")}
                      </span>
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      aria-pressed={editorMode === "split"}
                      data-testid="notes-mode-split"
                      onClick={() => setEditorMode("split")}
                      className={cn(
                        SEGMENT_BASE,
                        editorMode === "split" && SEGMENT_ACTIVE,
                      )}
                    >
                      <Columns className="h-3 w-3" />
                      <span className="hidden sm:inline">
                        {t("workspace.notes.mode.split")}
                      </span>
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      aria-pressed={editorMode === "preview"}
                      data-testid="notes-mode-preview"
                      onClick={() => setEditorMode("preview")}
                      className={cn(
                        SEGMENT_BASE,
                        editorMode === "preview" && SEGMENT_ACTIVE,
                      )}
                    >
                      <Eye className="h-3 w-3" />
                      <span className="hidden sm:inline">
                        {t("workspace.notes.mode.preview")}
                      </span>
                    </Button>
                  </div>

                  <input
                    ref={fileInputRef}
                    type="file"
                    accept="image/png,image/jpeg,image/webp,image/gif"
                    data-testid="note-image-input"
                    onChange={(e) => void handleUploadImage(e)}
                    className="hidden"
                  />
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    data-testid="note-upload-image-btn"
                    disabled={uploadingImage}
                    onClick={() => fileInputRef.current?.click()}
                    aria-label={t("workspace.notes.action.upload_image")}
                    title={t("workspace.notes.action.upload_image")}
                    className={cn(BTN_GHOST, "shrink-0")}
                  >
                    <ImagePlus className="h-3.5 w-3.5" />
                    <span className="hidden xl:inline">
                      {t("workspace.notes.action.upload_image")}
                    </span>
                  </Button>

                  <WorkspaceUIActions
                    point="notes.editor.toolbar"
                    context={{ note_id: selectedNote.id }}
                  />

                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    data-testid="note-revisions-btn"
                    aria-pressed={sidePanel === "revisions"}
                    aria-label={t("workspace.notes.action.revisions")}
                    title={t("workspace.notes.action.revisions")}
                    onClick={() =>
                      setSidePanel((prev) =>
                        prev === "revisions" ? "none" : "revisions",
                      )
                    }
                    className={cn(
                      BTN_GHOST,
                      "shrink-0",
                      sidePanel === "revisions" && BTN_GHOST_ACTIVE,
                    )}
                  >
                    <History className="h-3.5 w-3.5" />
                    <span className="hidden xl:inline">
                      {t("workspace.notes.action.revisions")}
                    </span>
                  </Button>

                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    data-testid="note-comments-btn"
                    aria-pressed={sidePanel === "comments"}
                    aria-label={t("workspace.notes.action.comments")}
                    title={t("workspace.notes.action.comments")}
                    onClick={() =>
                      setSidePanel((prev) =>
                        prev === "comments" ? "none" : "comments",
                      )
                    }
                    className={cn(
                      BTN_GHOST,
                      "shrink-0",
                      sidePanel === "comments" && BTN_GHOST_ACTIVE,
                    )}
                  >
                    <MessageSquare className="h-3.5 w-3.5" />
                    <span className="hidden xl:inline">
                      {t("workspace.notes.action.comments")}
                    </span>
                  </Button>

                  <div className="ml-auto flex shrink-0 items-center gap-2 pl-2">
                    <span
                      className={cn(
                        vellumTag,
                        "hidden tabular-nums sm:inline-flex",
                      )}
                    >
                      v{selectedNote.version}
                    </span>
                    {isDirty && !savingNote && (
                      <span
                        data-testid="note-unsaved-dot"
                        role="img"
                        aria-label={t("site_workbench.unsaved")}
                        title={t("site_workbench.unsaved")}
                        className="h-2 w-2 shrink-0 rounded-full bg-[var(--um-ink-muted)]"
                      />
                    )}
                    <Button
                      type="button"
                      size="sm"
                      data-testid="note-save-btn"
                      aria-label={
                        savingNote ? t("action.saving") : t("action.save")
                      }
                      disabled={savingNote}
                      onClick={() => void handleSaveNote()}
                      className={BTN_PRIMARY}
                    >
                      <Save className="h-3.5 w-3.5" />
                      <span className="hidden sm:inline">
                        {savingNote ? t("action.saving") : t("action.save")}
                      </span>
                    </Button>

                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      data-testid="note-delete-btn"
                      aria-label={t("action.delete")}
                      onClick={() => setDeleteNoteTarget(selectedNote)}
                      className={cn(
                        ICON_GHOST,
                        "hover:text-[var(--um-danger-strong)]",
                      )}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </div>

                {/* Linked Tasks & Linked Email Reference Chips */}
                <div
                  data-testid="note-links-bar"
                  className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1.5 border-b border-[var(--um-border)] px-4 py-2 text-xs md:px-6"
                >
                  {builtinAccess.tasks &&
                    draftTaskIds.map((taskId) => (
                      <span
                        key={`task-${taskId}`}
                        data-testid={`note-linked-task-${taskId}`}
                        className={cn(vellumTag, "gap-1")}
                      >
                        <Link
                          to={`/workspace/tasks?task=${taskId}`}
                          className="inline-flex items-center gap-1 underline-offset-4 hover:text-[var(--um-ink)] hover:underline"
                        >
                          <CheckSquare className="h-3 w-3" />
                          <span>
                            {t("workspace.notes.linked_task_prefix")}#{taskId}
                          </span>
                        </Link>
                        <button
                          type="button"
                          aria-label={t("action.remove")}
                          onClick={() =>
                            setDraftTaskIds((prev) =>
                              prev.filter((id) => id !== taskId),
                            )
                          }
                          className="ml-0.5 rounded-sm text-[var(--um-ink-muted)] hover:text-[var(--um-danger-strong)]"
                        >
                          <X className="h-3 w-3" />
                        </button>
                      </span>
                    ))}

                  {draftMessageRefs.map((ref, idx) => (
                    <span
                      key={`msg-${idx}`}
                      data-testid={`note-linked-email-${idx}`}
                      className={cn(vellumTag, "max-w-[260px] gap-1")}
                    >
                      {ref.folder && ref.uid ? (
                        <Link
                          to={`/workspace/mail/read?folder=${encodeURIComponent(ref.folder)}&uid=${ref.uid}`}
                          className="inline-flex min-w-0 items-center gap-1 underline-offset-4 hover:text-[var(--um-ink)] hover:underline"
                        >
                          <Mail className="h-3 w-3 shrink-0" />
                          <span className="truncate">{ref.subject}</span>
                        </Link>
                      ) : (
                        <>
                          <Mail className="h-3 w-3 shrink-0" />
                          <span className="truncate">{ref.subject}</span>
                        </>
                      )}
                      <button
                        type="button"
                        aria-label={t("action.remove")}
                        onClick={() =>
                          setDraftMessageRefs((prev) =>
                            prev.filter((_, i) => i !== idx),
                          )
                        }
                        className="ml-0.5 shrink-0 rounded-sm text-[var(--um-ink-muted)] hover:text-[var(--um-danger-strong)]"
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  ))}

                  {builtinAccess.tasks &&
                    (showLinkTaskInput ? (
                      <div className="relative inline-flex items-center gap-1">
                        <Input
                          data-testid="note-link-task-input"
                          value={linkTaskInput}
                          onChange={(e) => setLinkTaskInput(e.target.value)}
                          onKeyDown={(e) => {
                            if (e.key === "Enter") {
                              e.preventDefault();
                              handleAddLinkedTask();
                            } else if (e.key === "Escape") {
                              setShowLinkTaskInput(false);
                            }
                          }}
                          placeholder={t(
                            "workspace.notes.link_task_placeholder",
                          )}
                          className={cn(FIELD, "h-7 w-40 px-2.5 text-xs")}
                        />
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => handleAddLinkedTask()}
                          className={cn(BTN_SECONDARY, "h-7 px-2.5")}
                        >
                          {t("action.add")}
                        </Button>
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          aria-label={t("action.cancel")}
                          onClick={() => setShowLinkTaskInput(false)}
                          className={cn(ICON_GHOST, "h-7 w-7")}
                        >
                          <X className="h-3 w-3" />
                        </Button>
                        {filteredAvailableTasks.length > 0 && (
                          <div
                            data-testid="note-link-task-dropdown"
                            className="absolute left-0 top-8 z-30 max-h-48 w-64 overflow-auto rounded-lg border border-[var(--um-border)] bg-[var(--um-surface)] p-1 shadow-[var(--um-shadow-card)]"
                          >
                            {filteredAvailableTasks.map((task) => (
                              <button
                                key={task.id}
                                type="button"
                                data-testid={`note-link-task-option-${task.id}`}
                                onClick={() => handleAddLinkedTask(task.id)}
                                className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs hover:bg-[var(--um-row-hover)]"
                              >
                                <span className="shrink-0 font-mono text-[var(--um-ink-muted)]">
                                  #{task.id}
                                </span>
                                <span className="truncate">{task.title}</span>
                              </button>
                            ))}
                          </div>
                        )}
                      </div>
                    ) : (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        data-testid="note-add-task-link-btn"
                        onClick={() => setShowLinkTaskInput(true)}
                        className={cn(BTN_GHOST, "h-6 px-2 text-[11px]")}
                      >
                        <CheckSquare className="h-3 w-3" />
                        {t("workspace.notes.action.link_task")}
                      </Button>
                    ))}

                  {showLinkEmailInput ? (
                    <div className="inline-flex items-center gap-1">
                      <Input
                        data-testid="note-link-email-input"
                        value={linkEmailSubject}
                        onChange={(e) => setLinkEmailSubject(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter") {
                            e.preventDefault();
                            handleAddLinkedEmail();
                          } else if (e.key === "Escape") {
                            setLinkEmailSubject("");
                            setShowLinkEmailInput(false);
                          }
                        }}
                        placeholder={t(
                          "workspace.notes.link_email_placeholder",
                        )}
                        className={cn(FIELD, "h-7 w-40 px-2.5 text-xs")}
                      />
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={handleAddLinkedEmail}
                        className={cn(BTN_SECONDARY, "h-7 px-2.5")}
                      >
                        {t("action.add")}
                      </Button>
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        data-testid="note-link-email-cancel-btn"
                        aria-label={t("action.cancel")}
                        onClick={() => {
                          setLinkEmailSubject("");
                          setShowLinkEmailInput(false);
                        }}
                        className={cn(ICON_GHOST, "h-7 w-7")}
                      >
                        <X className="h-3 w-3" />
                      </Button>
                    </div>
                  ) : (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      data-testid="note-add-email-link-btn"
                      onClick={() => setShowLinkEmailInput(true)}
                      className={cn(BTN_GHOST, "h-6 px-2 text-[11px]")}
                    >
                      <Mail className="h-3 w-3" />
                      {t("workspace.notes.action.link_email")}
                    </Button>
                  )}
                </div>

                {/* Title + Editor & Split Preview */}
                <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
                  <div className={cn(columnCls, "shrink-0 pt-6 md:pt-8")}>
                    <Input
                      data-testid="note-title-input"
                      value={draftTitle}
                      onChange={(e) => setDraftTitle(e.target.value)}
                      placeholder={t("workspace.notes.title_placeholder")}
                      className="h-auto w-full rounded-none border-0 bg-transparent p-0 text-[26px] font-semibold leading-[1.25] tracking-[-0.025em] text-[var(--um-ink)] shadow-none placeholder:text-[var(--um-ink-muted)] focus-visible:ring-0"
                    />
                    <div className="mt-4 border-b border-[var(--um-border)]" />
                  </div>

                  <div className="flex min-h-0 flex-1 overflow-hidden">
                    {(editorMode === "edit" || editorMode === "split") && (
                      <div
                        className={cn(
                          "flex min-h-0 flex-1 flex-col overflow-auto pb-6 pt-4",
                          editorMode === "split" &&
                            "border-r border-[var(--um-border)]",
                        )}
                      >
                        <div className={cn(columnCls, "flex min-h-0 flex-1")}>
                          <Textarea
                            ref={textareaRef}
                            data-testid="note-markdown-editor"
                            value={draftContent}
                            onChange={(e) => setDraftContent(e.target.value)}
                            placeholder={t(
                              "workspace.notes.editor_placeholder",
                            )}
                            className="h-full min-h-[240px] w-full flex-1 resize-none rounded-none border-0 bg-transparent p-0 text-[15px] leading-[1.78] text-[var(--um-ink)] shadow-none placeholder:text-[var(--um-ink-muted)] focus-visible:ring-0"
                          />
                        </div>
                      </div>
                    )}

                    {(editorMode === "preview" || editorMode === "split") && (
                      <div
                        data-testid="note-preview-pane"
                        className={cn(
                          "min-h-0 flex-1 overflow-auto pb-8 pt-3",
                          editorMode === "split" &&
                            "bg-[var(--um-surface-subtle)]",
                        )}
                      >
                        <div className={columnCls}>
                          <MarkdownPreview
                            content={previewContent}
                            emptyText={t("workspace.notes.preview_empty")}
                          />
                        </div>
                      </div>
                    )}
                  </div>
                  <div
                    data-testid="notes-plugin-sidebar"
                    className={cn(columnCls, "shrink-0 pb-3 empty:hidden")}
                  >
                    <WorkspaceUIActions
                      point="notes.note.sidebar"
                      display="panel"
                      context={{
                        note_id: selectedNote.id,
                        space_id: selectedNote.space_id,
                      }}
                    />
                  </div>
                </div>
              </>
            )}
          </div>

          {/* Right Panel: Revision History or Comments */}
          {selectedNote && sidePanel !== "none" && (
            <>
              <div
                className="fixed inset-0 z-30 bg-black/20 xl:hidden"
                onClick={() => setSidePanel("none")}
              />
              <aside
                data-testid={`notes-panel-${sidePanel}`}
                className="fixed inset-y-0 right-0 z-40 flex w-80 max-w-[85vw] shrink-0 flex-col border-l border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--elev-dock)] xl:static xl:z-auto xl:shadow-none"
              >
                <div className="flex items-center justify-between gap-2 border-b border-[var(--um-border)] px-4 py-3">
                  <span className="min-w-0 flex-1 truncate text-sm font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
                    {sidePanel === "revisions"
                      ? t("workspace.notes.revisions.title")
                      : t("workspace.notes.comments.title")}
                  </span>
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    aria-label={t("action.close")}
                    onClick={() => setSidePanel("none")}
                    className={cn(ICON_GHOST, "h-7 w-7")}
                  >
                    <X className="h-3.5 w-3.5" />
                  </Button>
                </div>

                {sidePanel === "revisions" ? (
                  <div className="flex-1 overflow-auto px-4 py-1">
                    {loadingRevisions ? (
                      <p className="py-3 text-xs text-[var(--um-ink-muted)]">
                        {t("workspace.notes.revisions.loading")}
                      </p>
                    ) : revisions.length === 0 ? (
                      <p className="py-3 text-xs text-[var(--um-ink-muted)]">
                        {t("workspace.notes.revisions.empty")}
                      </p>
                    ) : (
                      revisions.map((rev) => (
                        <div
                          key={rev.id}
                          data-testid={`note-revision-${rev.id}`}
                          className="space-y-1.5 border-b border-[var(--um-border)] py-3 last:border-b-0"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className={cn(vellumTag, "tabular-nums")}>
                              v{rev.version}
                            </span>
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              data-testid={`note-restore-revision-${rev.id}`}
                              onClick={() => void handleRestoreRevision(rev.id)}
                              className={cn(
                                BTN_SECONDARY,
                                "h-7 px-2.5 text-[11px]",
                              )}
                            >
                              <RotateCcw className="h-3 w-3" />
                              {t("workspace.notes.revisions.restore")}
                            </Button>
                          </div>
                          <p className="truncate text-[13px] font-medium text-[var(--um-ink)]">
                            {rev.title}
                          </p>
                          {rev.editor_email && (
                            <p className="truncate text-[11.5px] text-[var(--um-ink-muted)]">
                              {rev.editor_email}
                            </p>
                          )}
                        </div>
                      ))
                    )}
                  </div>
                ) : (
                  <div className="flex min-h-0 flex-1 flex-col">
                    <div className="flex-1 overflow-auto px-4 py-1">
                      {loadingComments ? (
                        <p className="py-3 text-xs text-[var(--um-ink-muted)]">
                          {t("workspace.notes.comments.loading")}
                        </p>
                      ) : comments.length === 0 ? (
                        <p className="py-3 text-xs text-[var(--um-ink-muted)]">
                          {t("workspace.notes.comments.empty")}
                        </p>
                      ) : (
                        comments.map((comment) => (
                          <div
                            key={comment.id}
                            data-testid={`note-comment-${comment.id}`}
                            className="space-y-1 border-b border-[var(--um-border)] py-3 last:border-b-0"
                          >
                            <div className="flex items-center justify-between gap-2">
                              <span className="truncate text-[11.5px] font-medium text-[var(--um-ink-muted)]">
                                {comment.author_email ||
                                  t("workspace.notes.comments.anonymous")}
                              </span>
                              <Button
                                type="button"
                                size="icon"
                                variant="ghost"
                                data-testid={`note-comment-delete-${comment.id}`}
                                aria-label={t("action.delete")}
                                onClick={() => setDeleteCommentTarget(comment)}
                                className={cn(
                                  ICON_GHOST,
                                  "h-6 w-6 hover:text-[var(--um-danger-strong)]",
                                )}
                              >
                                <Trash2 className="h-3 w-3" />
                              </Button>
                            </div>
                            <p className="whitespace-pre-wrap text-[13px] leading-relaxed text-[var(--um-ink)]">
                              {comment.body}
                            </p>
                          </div>
                        ))
                      )}
                    </div>

                    <form
                      onSubmit={(e) => void handleAddComment(e)}
                      className="flex items-center gap-1.5 border-t border-[var(--um-border)] p-3"
                    >
                      <Input
                        data-testid="note-comment-input"
                        value={commentBody}
                        onChange={(e) => setCommentBody(e.target.value)}
                        placeholder={t("workspace.notes.comments.placeholder")}
                        className={cn(FIELD, "h-8 flex-1 text-xs")}
                      />
                      <Button
                        type="submit"
                        size="icon"
                        data-testid="note-comment-submit"
                        aria-label={t("workspace.notes.comments.send")}
                        className="h-8 w-8 shrink-0 rounded-lg bg-[var(--um-cta)] text-[var(--um-cta-foreground)] hover:bg-[var(--um-cta-hover)]"
                      >
                        <Send className="h-3.5 w-3.5" />
                      </Button>
                    </form>
                  </div>
                )}
              </aside>
            </>
          )}
        </div>

        {/* Create Note Space Dialog */}
        <Dialog open={spaceDialogOpen} onOpenChange={setSpaceDialogOpen}>
          <DialogContent
            data-testid="note-space-dialog"
            className={DIALOG_CONTENT}
          >
            <DialogHeader>
              <DialogTitle className={DIALOG_TITLE}>
                {t("workspace.notes.space_dialog.title")}
              </DialogTitle>
              <DialogDescription className={DIALOG_DESC}>
                {t("workspace.notes.space_dialog.desc")}
              </DialogDescription>
            </DialogHeader>

            <form
              onSubmit={(e) => void handleCreateSpace(e)}
              className="space-y-4"
            >
              <div className="space-y-1.5">
                <Label htmlFor="note-space-name" className={LABEL}>
                  {t("workspace.notes.space_dialog.name")}
                </Label>
                <Input
                  id="note-space-name"
                  data-testid="note-space-name-input"
                  value={newSpaceName}
                  onChange={(e) => setNewSpaceName(e.target.value)}
                  placeholder={t(
                    "workspace.notes.space_dialog.name_placeholder",
                  )}
                  autoFocus
                  className={cn(FIELD, "h-9")}
                />
              </div>

              <div className="space-y-1.5">
                <Label className={LABEL}>
                  {t("workspace.notes.space_dialog.visibility")}
                </Label>
                <Select
                  value={newSpaceVisibility}
                  onValueChange={(v) =>
                    setNewSpaceVisibility(v as NoteSpaceVisibility)
                  }
                >
                  <SelectTrigger
                    data-testid="note-space-visibility-select"
                    className={cn(FIELD, "h-9")}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent className={SELECT_CONTENT}>
                    <SelectItem value="personal">
                      {t("workspace.notes.visibility.personal")}
                    </SelectItem>
                    <SelectItem value="department">
                      {t("workspace.notes.visibility.department")}
                    </SelectItem>
                    <SelectItem value="group">
                      {t("workspace.notes.visibility.group")}
                    </SelectItem>
                    <SelectItem value="team">
                      {t("workspace.notes.visibility.team")}
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => setSpaceDialogOpen(false)}
                  className={cn(BTN_SECONDARY, "h-9")}
                >
                  {t("action.cancel")}
                </Button>
                <Button
                  type="submit"
                  data-testid="note-space-submit"
                  className={cn(BTN_PRIMARY, "h-9 px-4")}
                >
                  {t("workspace.notes.action.create_space")}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>

        {/* Rename Note Space Dialog */}
        <Dialog
          open={renameSpaceTarget !== null}
          onOpenChange={(open) => {
            if (!open) setRenameSpaceTarget(null);
          }}
        >
          <DialogContent
            data-testid="note-space-rename-dialog"
            className={DIALOG_CONTENT}
          >
            <DialogHeader>
              <DialogTitle className={DIALOG_TITLE}>
                {t("workspace.notes.space_rename_dialog.title")}
              </DialogTitle>
              <DialogDescription className={DIALOG_DESC}>
                {t("workspace.notes.space_rename_dialog.desc")}
              </DialogDescription>
            </DialogHeader>

            <form
              onSubmit={(e) => void handleRenameSpace(e)}
              className="space-y-4"
            >
              <div className="space-y-1.5">
                <Label htmlFor="note-space-rename-input" className={LABEL}>
                  {t("workspace.notes.space_dialog.name")}
                </Label>
                <Input
                  id="note-space-rename-input"
                  data-testid="note-space-rename-input"
                  value={renameSpaceName}
                  onChange={(e) => setRenameSpaceName(e.target.value)}
                  placeholder={t(
                    "workspace.notes.space_dialog.name_placeholder",
                  )}
                  autoFocus
                  className={cn(FIELD, "h-9")}
                />
              </div>

              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => setRenameSpaceTarget(null)}
                  className={cn(BTN_SECONDARY, "h-9")}
                >
                  {t("action.cancel")}
                </Button>
                <Button
                  type="submit"
                  data-testid="note-space-rename-submit"
                  className={cn(BTN_PRIMARY, "h-9 px-4")}
                >
                  {t("action.save")}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>

        {/* Delete Note Space Confirm */}
        <ConfirmDialog
          open={deleteSpaceTarget !== null}
          onOpenChange={(open) => {
            if (!open) setDeleteSpaceTarget(null);
          }}
          title={t("workspace.notes.space_delete_dialog.title")}
          description={t("workspace.notes.space_delete_dialog.desc", {
            name: deleteSpaceTarget?.name ?? "",
          })}
          confirmLabel={t("action.delete")}
          destructive
          onConfirm={() => void handleDeleteSpace()}
        />

        {/* Delete Note Confirm */}
        <ConfirmDialog
          open={deleteNoteTarget !== null}
          onOpenChange={(open) => {
            if (!open) setDeleteNoteTarget(null);
          }}
          title={t("action.delete")}
          description={deleteNoteTarget?.title || t("workspace.notes.untitled")}
          confirmLabel={t("action.delete")}
          destructive
          onConfirm={() => void handleDeleteNote()}
        />

        {/* Delete Comment Confirm */}
        <ConfirmDialog
          open={deleteCommentTarget !== null}
          onOpenChange={(open) => {
            if (!open) setDeleteCommentTarget(null);
          }}
          title={t("action.delete")}
          description={deleteCommentTarget?.body ?? ""}
          confirmLabel={t("action.delete")}
          destructive
          onConfirm={() => void handleDeleteComment()}
        />

        {/* Unsaved Changes Confirm */}
        <ConfirmDialog
          open={pendingSwitch !== null}
          onOpenChange={(open) => {
            if (!open) setPendingSwitch(null);
          }}
          title={t(
            "page.webmail.close_window_warning",
            "You have unsaved changes.",
          )}
          destructive
          onConfirm={handleConfirmDiscardSwitch}
        />
      </div>
    </NotesAppDataProvider>
  );
}

export function NotesPage() {
  const Template = NotesPageDefault;
  return <Template />;
}

export default NotesPage;
