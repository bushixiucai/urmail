import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiRequestError } from "@/lib/api/client";
import {
  StepUpCancelledError,
  isStepUpRequiredError,
  useStepUpRetry,
} from "./use-step-up-retry";

vi.mock("./step-up-dialog", () => ({
  StepUpDialog: ({
    open,
    title,
    onOpenChange,
    onVerified,
  }: {
    open: boolean;
    title?: string;
    onOpenChange: (open: boolean) => void;
    onVerified: (token: string, method: string) => void;
  }) =>
    open ? (
      <div data-testid="dialog">
        <span>{title}</span>
        {/* Mirrors the real dialog: close first, then report the token. */}
        <button
          type="button"
          onClick={() => {
            onOpenChange(false);
            onVerified("tok-1", "totp");
          }}
        >
          verify
        </button>
        <button type="button" onClick={() => onOpenChange(false)}>
          cancel
        </button>
      </div>
    ) : null,
}));

type Run = (token?: string) => Promise<string>;

function Harness({
  run,
  proactive,
  onResult,
}: {
  run: Run;
  proactive?: boolean;
  onResult: (outcome: { value?: string; error?: unknown }) => void;
}) {
  const { withStepUp, stepUpDialog } = useStepUpRetry();
  return (
    <div>
      <button
        type="button"
        onClick={() =>
          void withStepUp(run, { proactive, title: "Confirm" }).then(
            (value) => onResult({ value }),
            (error: unknown) => onResult({ error }),
          )
        }
      >
        go
      </button>
      {stepUpDialog}
    </div>
  );
}

function stepUpRequired() {
  return Object.assign(new Error("step-up"), { code: "STEP_UP_REQUIRED" });
}

afterEach(cleanup);

describe("isStepUpRequiredError", () => {
  it("matches only errors carrying the STEP_UP_REQUIRED code", () => {
    expect(isStepUpRequiredError(stepUpRequired())).toBe(true);
    expect(isStepUpRequiredError(new Error("x"))).toBe(false);
    expect(
      isStepUpRequiredError(
        Object.assign(new Error("x"), { code: "FORBIDDEN" }),
      ),
    ).toBe(false);
    expect(isStepUpRequiredError({ code: "STEP_UP_REQUIRED" })).toBe(false);
  });

  it("recognises the code on both 403 (console) and 401 (Open API) answers", () => {
    for (const status of [401, 403]) {
      expect(
        isStepUpRequiredError(
          new ApiRequestError(status, {
            error: { code: "STEP_UP_REQUIRED" },
          }),
        ),
        String(status),
      ).toBe(true);
    }
    expect(
      isStepUpRequiredError(
        new ApiRequestError(401, { error: { code: "UNAUTHORIZED" } }),
      ),
    ).toBe(false);
  });
});

describe("useStepUpRetry", () => {
  it("does not prompt when the request succeeds without step-up", async () => {
    const run = vi.fn<Run>().mockResolvedValue("ok");
    const onResult = vi.fn();
    render(<Harness run={run} onResult={onResult} />);

    await act(async () => fireEvent.click(screen.getByText("go")));

    expect(run).toHaveBeenCalledTimes(1);
    expect(run).toHaveBeenCalledWith(undefined);
    expect(onResult).toHaveBeenCalledWith({ value: "ok" });
    expect(screen.queryByTestId("dialog")).toBeNull();
  });

  it("prompts on STEP_UP_REQUIRED and retries once with the new token", async () => {
    const run = vi
      .fn<Run>()
      .mockRejectedValueOnce(stepUpRequired())
      .mockResolvedValueOnce("done");
    const onResult = vi.fn();
    render(<Harness run={run} onResult={onResult} />);

    await act(async () => fireEvent.click(screen.getByText("go")));
    expect(screen.getByText("Confirm")).toBeTruthy();
    expect(run).toHaveBeenCalledTimes(1);

    await act(async () => fireEvent.click(screen.getByText("verify")));

    expect(run.mock.calls).toEqual([[undefined], ["tok-1"]]);
    expect(onResult).toHaveBeenCalledWith({ value: "done" });
    expect(screen.queryByTestId("dialog")).toBeNull();
  });

  it("prompts and retries once for a 401 STEP_UP_REQUIRED from the Open API", async () => {
    const run = vi
      .fn<Run>()
      .mockRejectedValueOnce(
        new ApiRequestError(401, { error: { code: "STEP_UP_REQUIRED" } }),
      )
      .mockResolvedValueOnce("done");
    const onResult = vi.fn();
    render(<Harness run={run} onResult={onResult} />);

    await act(async () => fireEvent.click(screen.getByText("go")));
    expect(screen.getByText("Confirm")).toBeTruthy();
    await act(async () => fireEvent.click(screen.getByText("verify")));

    expect(run.mock.calls).toEqual([[undefined], ["tok-1"]]);
    expect(onResult).toHaveBeenCalledWith({ value: "done" });
  });

  it("retries only once: a second STEP_UP_REQUIRED is surfaced to the caller", async () => {
    const second = stepUpRequired();
    const run = vi
      .fn<Run>()
      .mockRejectedValueOnce(stepUpRequired())
      .mockRejectedValueOnce(second);
    const onResult = vi.fn();
    render(<Harness run={run} onResult={onResult} />);

    await act(async () => fireEvent.click(screen.getByText("go")));
    await act(async () => fireEvent.click(screen.getByText("verify")));

    expect(run).toHaveBeenCalledTimes(2);
    expect(onResult).toHaveBeenCalledWith({ error: second });
    expect(screen.queryByTestId("dialog")).toBeNull();
  });

  it("passes other errors through without prompting", async () => {
    const boom = new Error("boom");
    const run = vi.fn<Run>().mockRejectedValue(boom);
    const onResult = vi.fn();
    render(<Harness run={run} onResult={onResult} />);

    await act(async () => fireEvent.click(screen.getByText("go")));

    expect(onResult).toHaveBeenCalledWith({ error: boom });
    expect(screen.queryByTestId("dialog")).toBeNull();
  });

  it("rejects with StepUpCancelledError when the dialog is dismissed", async () => {
    const run = vi.fn<Run>().mockRejectedValue(stepUpRequired());
    const onResult = vi.fn();
    render(<Harness run={run} onResult={onResult} />);

    await act(async () => fireEvent.click(screen.getByText("go")));
    await act(async () => fireEvent.click(screen.getByText("cancel")));

    expect(run).toHaveBeenCalledTimes(1);
    expect(onResult.mock.calls[0]?.[0].error).toBeInstanceOf(
      StepUpCancelledError,
    );
    expect(screen.queryByTestId("dialog")).toBeNull();
  });

  it("asks first and calls once with the token when proactive", async () => {
    const run = vi.fn<Run>().mockResolvedValue("ok");
    const onResult = vi.fn();
    render(<Harness run={run} proactive onResult={onResult} />);

    await act(async () => fireEvent.click(screen.getByText("go")));
    expect(run).not.toHaveBeenCalled();

    await act(async () => fireEvent.click(screen.getByText("verify")));
    expect(run.mock.calls).toEqual([["tok-1"]]);
    expect(onResult).toHaveBeenCalledWith({ value: "ok" });
  });
});
