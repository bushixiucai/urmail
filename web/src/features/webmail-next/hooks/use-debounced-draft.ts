// web/src/features/webmail-next/hooks/use-debounced-draft.ts
import { useState, useEffect, useRef, useCallback } from "react";
import { ApiRequestError } from "@/lib/api/client";
import {
  deleteDraft,
  getMailboxAddress,
  saveDraft,
  type OutgoingAttachment,
} from "@/features/webmail/mailbox-api";

interface DraftPayload {
  from?: string;
  to: string[];
  cc?: string[];
  bcc?: string[];
  subject: string;
  text: string;
  html?: string;
  attachments?: OutgoingAttachment[];
  /**
   * Original Message-ID when this draft continues a reply/reply-all. Kept in
   * the persisted payload so resuming the draft still threads the message;
   * fresh and forward drafts never set it (v0.6.22 semantics).
   */
  in_reply_to?: string;
  uid?: number;
  uid_validity?: number;
}

/**
 * Local draft stash durability (REVIEW-UX-002): `localStorage` so the only
 * copy of an unsent draft survives both page refreshes and full browser
 * restarts — the server copy is not guaranteed while the drafts endpoint is
 * gated. The mailbox address scopes the stash when a browser is shared.
 */
const STORAGE_KEY = "urmail.webmail.active_draft";

function hasDraftContent(draft: DraftPayload | Partial<DraftPayload>): boolean {
  return Boolean(
    (draft.subject ?? "").trim() ||
    (draft.text ?? "").trim() ||
    (draft.html ?? "").trim() ||
    (draft.to ?? []).length > 0 ||
    (draft.cc ?? []).length > 0 ||
    (draft.bcc ?? []).length > 0 ||
    (draft.attachments ?? []).length > 0,
  );
}

function readStoredDraft(key: string | null): DraftPayload | null {
  if (!key) return null;
  try {
    const stored = localStorage.getItem(key);
    return stored ? (JSON.parse(stored) as DraftPayload) : null;
  } catch {
    return null;
  }
}

function writeStoredDraft(key: string | null, draft: DraftPayload): void {
  if (!key) return;
  try {
    localStorage.setItem(key, JSON.stringify(draft));
  } catch {
    // ignore unavailable storage
  }
}

const EMPTY_DRAFT: DraftPayload = {
  to: [],
  cc: [],
  bcc: [],
  subject: "",
  text: "",
  html: "",
  attachments: [],
};

export function useDebouncedDraft(
  initialDraft?: Partial<DraftPayload>,
  defaultFrom?: string,
) {
  const mailbox = getMailboxAddress()?.toLowerCase();
  const storageKey = mailbox ? `${STORAGE_KEY}:${mailbox}` : null;
  const restoredFromStashRef = useRef(false);
  const [draft, setDraftState] = useState<DraftPayload>(() => {
    if (initialDraft) {
      return {
        from: initialDraft.from,
        to: initialDraft.to || [],
        cc: initialDraft.cc || [],
        bcc: initialDraft.bcc || [],
        subject: initialDraft.subject || "",
        text: initialDraft.text || "",
        html: initialDraft.html || "",
        attachments: initialDraft.attachments || [],
        in_reply_to: initialDraft.in_reply_to,
        uid: initialDraft.uid,
        uid_validity: initialDraft.uid_validity,
      };
    }
    if (typeof window !== "undefined") {
      const stored = readStoredDraft(storageKey);
      if (stored && hasDraftContent(stored)) {
        restoredFromStashRef.current = true;
        return {
          ...EMPTY_DRAFT,
          ...stored,
        };
      }
    }
    return { ...EMPTY_DRAFT };
  });
  /** True when this composer mounted from the local stash, not fresh input. */
  const restoredFromStash = restoredFromStashRef.current;

  const draftRef = useRef(draft);
  draftRef.current = draft;

  const [isSaving, setIsSaving] = useState(false);
  const [lastSavedAt, setLastSavedAt] = useState<string | null>(null);
  const [lastSaveFailed, setLastSaveFailed] = useState(false);
  const [saveErrorCode, setSaveErrorCode] = useState<string | null>(null);
  const inFlight = useRef<Promise<boolean> | null>(null);
  const debounceTimerRef = useRef<NodeJS.Timeout | null>(null);

  const saveToServer = useCallback(
    async (currentDraft: DraftPayload): Promise<boolean> => {
      // Only save if there is content to save
      if (!hasDraftContent(currentDraft)) return true;

      setIsSaving(true);
      // A new attempt supersedes the previous failure indication; there is
      // deliberately no silent automatic retry loop — explicit retry and the
      // post-restore attempt are the recovery paths.
      setLastSaveFailed(false);
      setSaveErrorCode(null);
      try {
        // 1. Local durable backup (localStorage, survives refresh+restart)
        writeStoredDraft(storageKey, currentDraft);

        // 2. Server IMAP APPEND
        const res = await saveDraft({
          from: currentDraft.from || defaultFrom || undefined,
          to: currentDraft.to,
          cc: currentDraft.cc,
          bcc: currentDraft.bcc,
          subject: currentDraft.subject,
          text: currentDraft.text,
          html: currentDraft.html,
          attachments: currentDraft.attachments,
          in_reply_to: currentDraft.in_reply_to,
          uid: currentDraft.uid,
          uid_validity: currentDraft.uid_validity,
        });

        if (res.saved) {
          const saved = {
            ...draftRef.current,
            from: draftRef.current.from || defaultFrom || undefined,
            uid: res.uid,
            uid_validity: res.uid_validity,
          };
          draftRef.current = saved;
          setDraftState(saved);
          writeStoredDraft(storageKey, saved);
          // REVIEW-UIUX-014 (QA pr164 single point): same-source h23 clock
          // as the list/reading panes — never the locale-default 12h form.
          setLastSavedAt(
            new Intl.DateTimeFormat(undefined, {
              hour: "2-digit",
              minute: "2-digit",
              second: "2-digit",
              hour12: false,
              hourCycle: "h23",
            }).format(new Date()),
          );
          return true;
        }
        // The server answered without confirming the save: the draft exists
        // locally only, and the UI must not present it as saved.
        setLastSaveFailed(true);
        return false;
      } catch (error) {
        if (error instanceof ApiRequestError) {
          setSaveErrorCode(error.code);
        }
        // Surface the failure instead of failing silently; the local
        // durable backup keeps the current input and attachments intact.
        setLastSaveFailed(true);
        return false;
      } finally {
        setIsSaving(false);
      }
    },
    [defaultFrom, storageKey],
  );

  const saveLatest = useCallback(async (): Promise<boolean> => {
    if (inFlight.current) await inFlight.current;
    if (inFlight.current) return inFlight.current;
    const attempt = saveToServer(draftRef.current);
    inFlight.current = attempt;
    try {
      return await attempt;
    } finally {
      if (inFlight.current === attempt) inFlight.current = null;
    }
  }, [saveToServer]);

  const cancelDebounce = useCallback(() => {
    if (debounceTimerRef.current) clearTimeout(debounceTimerRef.current);
    debounceTimerRef.current = null;
  }, []);

  const updateDraft = useCallback(
    (updates: Partial<DraftPayload>) => {
      const next = { ...draftRef.current, ...updates };
      draftRef.current = next;
      setDraftState(next);
      writeStoredDraft(storageKey, next);
      cancelDebounce();
      debounceTimerRef.current = setTimeout(() => {
        debounceTimerRef.current = null;
        void saveLatest();
      }, 2000);
    },
    [cancelDebounce, saveLatest, storageKey],
  );

  const retrySave = useCallback((): Promise<boolean> => {
    cancelDebounce();
    return saveLatest();
  }, [cancelDebounce, saveLatest]);

  const flushPending = useCallback(() => {
    if (debounceTimerRef.current) return retrySave();
    if (inFlight.current) return inFlight.current;
    if (!draftRef.current.uid && hasDraftContent(draftRef.current)) {
      return retrySave();
    }
    return null;
  }, [retrySave]);

  const clearDraft = useCallback(() => {
    cancelDebounce();
    try {
      if (storageKey) localStorage.removeItem(storageKey);
    } catch {
      // ignore unavailable storage
    }
    draftRef.current = EMPTY_DRAFT;
    setDraftState(EMPTY_DRAFT);
    setLastSavedAt(null);
    setLastSaveFailed(false);
    setSaveErrorCode(null);
  }, [cancelDebounce, storageKey]);

  const discardDraft = useCallback(async (): Promise<boolean> => {
    cancelDebounce();
    if (inFlight.current) await inFlight.current;
    const { uid, uid_validity: validity } = draftRef.current;
    if (uid && validity) {
      try {
        await deleteDraft(uid, validity);
      } catch (error) {
        setSaveErrorCode(error instanceof ApiRequestError ? error.code : null);
        setLastSaveFailed(true);
        return false;
      }
    }
    clearDraft();
    return true;
  }, [cancelDebounce, clearDraft]);

  useEffect(() => {
    return () => {
      if (debounceTimerRef.current) {
        clearTimeout(debounceTimerRef.current);
      }
    };
  }, []);

  return {
    draft,
    updateDraft,
    clearDraft,
    discardDraft,
    isSaving,
    lastSavedAt,
    lastSaveFailed,
    saveErrorCode,
    retrySave,
    flushPending,
    restoredFromStash,
  };
}
