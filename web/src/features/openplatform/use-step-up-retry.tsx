import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { StepUpDialog } from "./step-up-dialog";

/** Error code the backend answers with when a step-up token is required. */
export const STEP_UP_REQUIRED_CODE = "STEP_UP_REQUIRED";

/** Thrown by `withStepUp` when the user dismisses the verification dialog. */
export class StepUpCancelledError extends Error {
  constructor() {
    super("step-up verification cancelled");
    this.name = "StepUpCancelledError";
  }
}

export function isStepUpCancelled(err: unknown): boolean {
  return err instanceof StepUpCancelledError;
}

/**
 * True for the backend's `STEP_UP_REQUIRED` answer: 403 from the console API
 * and 401 from the Open API. The HTTP status is deliberately ignored; the
 * error `code` is the contract. Duck-typed on `code` so it also works for
 * errors that crossed a module boundary.
 */
export function isStepUpRequiredError(err: unknown): boolean {
  return (
    err instanceof Error &&
    (err as { code?: unknown }).code === STEP_UP_REQUIRED_CODE
  );
}

export interface StepUpPromptOptions {
  title?: string;
  description?: string;
}

export interface WithStepUpOptions extends StepUpPromptOptions {
  /**
   * Ask for verification before the first attempt. Use it for endpoints that
   * always require step-up; leave it off when the backend only requires it
   * for some requests (e.g. publishing a theme that carries code).
   */
  proactive?: boolean;
}

interface PendingPrompt {
  resolve: (token: string) => void;
  reject: (err: unknown) => void;
}

/**
 * Wraps the shared step-up flow: run a request, and when the backend answers
 * `STEP_UP_REQUIRED` open the re-verification dialog and retry exactly once
 * with the fresh token. The caller renders `stepUpDialog` somewhere in its
 * tree and treats `StepUpCancelledError` as "the user backed out".
 */
export function useStepUpRetry(): {
  withStepUp: <T>(
    run: (stepUpToken?: string) => Promise<T>,
    options?: WithStepUpOptions,
  ) => Promise<T>;
  stepUpDialog: ReactNode;
} {
  const [prompt, setPrompt] = useState<StepUpPromptOptions | null>(null);
  const pendingRef = useRef<PendingPrompt | null>(null);

  const settle = useCallback((fn: (pending: PendingPrompt) => void) => {
    const pending = pendingRef.current;
    pendingRef.current = null;
    setPrompt(null);
    if (pending) fn(pending);
  }, []);

  useEffect(
    () => () => {
      const pending = pendingRef.current;
      pendingRef.current = null;
      pending?.reject(new StepUpCancelledError());
    },
    [],
  );

  const requestToken = useCallback(
    (options: StepUpPromptOptions) =>
      new Promise<string>((resolve, reject) => {
        pendingRef.current?.reject(new StepUpCancelledError());
        pendingRef.current = { resolve, reject };
        setPrompt({ title: options.title, description: options.description });
      }),
    [],
  );

  const withStepUp = useCallback(
    async <T,>(
      run: (stepUpToken?: string) => Promise<T>,
      options: WithStepUpOptions = {},
    ): Promise<T> => {
      if (!options.proactive) {
        try {
          return await run(undefined);
        } catch (err) {
          if (!isStepUpRequiredError(err)) throw err;
        }
      }
      const token = await requestToken(options);
      // The single retry: a second failure is reported to the caller as is.
      return run(token);
    },
    [requestToken],
  );

  const stepUpDialog = (
    <StepUpDialog
      open={prompt !== null}
      title={prompt?.title}
      description={prompt?.description}
      onOpenChange={(open) => {
        if (open) return;
        // The dialog reports `onOpenChange(false)` right before `onVerified`
        // on success, so only cancel if no token arrived in this tick.
        const pending = pendingRef.current;
        queueMicrotask(() => {
          if (pendingRef.current === pending && pending) {
            settle((p) => p.reject(new StepUpCancelledError()));
          }
        });
      }}
      onVerified={(token) => settle((p) => p.resolve(token))}
    />
  );

  return { withStepUp, stepUpDialog };
}
