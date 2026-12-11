import { afterEach, expect, it, vi } from "vitest";
import { searchWorkspace, type WorkspaceSearchGroup } from "./workspace-search";

afterEach(() => vi.unstubAllGlobals());

it("sends the term only in the POST body and publishes the first complete batch immediately", async () => {
  const secret = "private-query-fixture";
  const received: WorkspaceSearchGroup[] = [];
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const stream = new ReadableStream<Uint8Array>({
    start(value) {
      controller = value;
    },
  });
  const fetcher = vi.fn().mockResolvedValue(new Response(stream));
  vi.stubGlobal("fetch", fetcher);
  const result = searchWorkspace(
    secret,
    new AbortController().signal,
    (group) => received.push(group),
  );
  const [path, req] = fetcher.mock.calls[0];
  expect(path).toBe("/api/v1/workspace/search");
  expect(req.method).toBe("POST");
  expect(req.headers.get("Accept")).toBe("application/x-ndjson");
  expect(JSON.parse(req.body)).toEqual({ query: secret });
  const encoder = new TextEncoder();
  const first = {
    source: "notes",
    status: "ok",
    items: [
      { id: "1", type: "note", title: "消息", link: "/workspace/notes?note=1" },
    ],
  };
  const bytes = encoder.encode(JSON.stringify(first) + "\n");
  const split = bytes.indexOf(0xe6) + 1;
  controller.enqueue(bytes.slice(0, split));
  controller.enqueue(bytes.slice(split));
  await vi.waitFor(() => expect(received).toEqual([first]));
  controller.enqueue(
    encoder.encode('{"source":"tasks","status":"timeout","items":[]}\n'),
  );
  controller.close();
  await result;
  expect(received[1].status).toBe("timeout");
});

it("forwards safe_mode=1 when safeMode is enabled", async () => {
  const received: WorkspaceSearchGroup[] = [];
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.close();
    },
  });
  const fetcher = vi.fn().mockResolvedValue(new Response(stream));
  vi.stubGlobal("fetch", fetcher);
  await searchWorkspace(
    "hello",
    new AbortController().signal,
    (group) => received.push(group),
    true,
  );
  const [path, req] = fetcher.mock.calls[0];
  expect(path).toBe("/api/v1/workspace/search?safe_mode=1");
  expect(req.method).toBe("POST");
  expect(JSON.parse(req.body)).toEqual({ query: "hello" });
});
