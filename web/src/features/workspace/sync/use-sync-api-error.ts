import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { ApiRequestError } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import {
  isSyncConfirmCancelled,
  lockReasonFromError,
} from "./sync-confirm-flow";
import { lockReasonKey } from "./sync-labels";

/**
 * 在通用错误文案之上补充 M5 的上下文：
 * - 用户取消确认对话框 → 空串（静默放弃，不报错）；
 * - `SYNC_ITEM_LOCKED` → 追加锁定原因说明；
 * - `SYNC_NOTIFY_RATE_LIMITED` 等带 `Retry-After` → 追加「N 分钟后可重试」。
 */
export function useSyncAwareApiError(): (err: unknown) => string {
  const { t } = useTranslation();
  const apiError = useApiErrorMessage();
  return useCallback(
    (err: unknown) => {
      if (isSyncConfirmCancelled(err)) return "";
      let text = apiError(err);
      const reason = lockReasonFromError(err);
      if (reason) text += " " + t(lockReasonKey(reason));
      if (err instanceof ApiRequestError && err.retryAfterMs) {
        text +=
          " " +
          t("workspace.sync.retry_after", {
            minutes: Math.max(1, Math.ceil(err.retryAfterMs / 60000)),
          });
      }
      return text;
    },
    [apiError, t],
  );
}
