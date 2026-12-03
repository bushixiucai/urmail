import { useRef } from "react";
import { ApiRequestError } from "@/lib/api/client";
import {
  scheduleSend,
  sendMessage,
  type SendMessageRequest,
  type ScheduleSendRequest,
} from "@/features/webmail/mailbox-api";

/** Reconcile a lost response against the same server intention and draft. */
export function useScheduledDraft() {
  const attempt = useRef<{ key: string; body: ScheduleSendRequest } | null>(
    null,
  );
  const submit = async (prepare: () => Promise<ScheduleSendRequest>) => {
    if (!attempt.current) {
      const body = await prepare();
      attempt.current = { key: crypto.randomUUID(), body };
    }
    try {
      const item = await scheduleSend(
        attempt.current.body,
        attempt.current.key,
      );
      if (!item?.id || !item.status)
        throw new Error("Missing schedule receipt");
      attempt.current = null;
      return item;
    } catch (error) {
      if (error instanceof ApiRequestError && error.status < 500)
        attempt.current = null;
      throw error;
    }
  };
  return { submit, attempt };
}

/** Replay the same payload and key until the SMTP ledger records a decision. */
export function useDirectDraftSend() {
  const attempt = useRef<{ key: string; body: SendMessageRequest } | null>(
    null,
  );
  const submit = async (prepare: () => Promise<SendMessageRequest>) => {
    if (!attempt.current) {
      const body = await prepare();
      attempt.current = { key: crypto.randomUUID(), body };
    }
    try {
      const result = await sendMessage(
        attempt.current.body,
        attempt.current.key,
      );
      if (!result.sent) {
        if (result.receipt?.status === "rejected") attempt.current = null;
        throw new Error("SMTP submission was not confirmed");
      }
      attempt.current = null;
    } catch (error) {
      if (
        error instanceof ApiRequestError &&
        error.status < 500 &&
        error.code !== "MAILBOX_SEND_UNCERTAIN"
      )
        attempt.current = null;
      throw error;
    }
  };
  return { submit, attempt };
}
