import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Check, Copy, Play, Search, Terminal } from "lucide-react";
import { getSessionToken } from "@/lib/api/client";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";

export interface ParsedOperation {
  method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  path: string;
  tag: string;
  summary: string;
  operationId: string;
}

export function parseOpenApiYamlOperations(
  yamlText: string,
): ParsedOperation[] {
  const lines = yamlText.split(/\r?\n/);
  const ops: ParsedOperation[] = [];
  let inPaths = false;
  let currentPath = "";
  let currentMethod: ParsedOperation["method"] | "" = "";
  let currentTag = "General";
  let currentSummary = "";
  let currentOpId = "";

  const flush = () => {
    if (currentPath && currentMethod) {
      ops.push({
        method: currentMethod,
        path: currentPath,
        tag: currentTag || "General",
        summary: currentSummary || currentPath,
        operationId: currentOpId,
      });
    }
    currentMethod = "";
    currentTag = "General";
    currentSummary = "";
    currentOpId = "";
  };

  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;
    const indent = line.length - line.trimStart().length;

    if (indent === 0) {
      flush();
      inPaths = trimmed === "paths:";
      currentPath = "";
      continue;
    }
    if (!inPaths) continue;

    if (indent === 2 && trimmed.startsWith("/") && trimmed.endsWith(":")) {
      flush();
      currentPath = trimmed.slice(0, -1);
      continue;
    }
    if (indent === 4 && currentPath && trimmed.endsWith(":")) {
      flush();
      const m = trimmed.slice(0, -1).toUpperCase();
      if (
        m === "GET" ||
        m === "POST" ||
        m === "PUT" ||
        m === "PATCH" ||
        m === "DELETE"
      ) {
        currentMethod = m;
      }
      continue;
    }
    if (currentMethod && indent >= 6) {
      if (trimmed.startsWith("summary:")) {
        currentSummary = trimmed.slice("summary:".length).trim();
      } else if (trimmed.startsWith("operationId:")) {
        currentOpId = trimmed.slice("operationId:".length).trim();
      } else if (trimmed.startsWith("tags:")) {
        const inline = trimmed.slice("tags:".length).trim();
        const match = /^\[([^\]]+)\]/.exec(inline);
        if (match) {
          currentTag = match[1]
            .split(",")[0]
            .trim()
            .replace(/^["']|["']$/g, "");
        }
      }
    }
  }
  flush();
  return ops;
}

const METHOD_COLORS: Record<ParsedOperation["method"], string> = {
  GET: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
  POST: "bg-blue-500/15 text-blue-700 dark:text-blue-300 border-blue-500/30",
  PATCH:
    "bg-amber-500/15 text-amber-700 dark:text-amber-300 border-amber-500/30",
  PUT: "bg-amber-500/15 text-amber-700 dark:text-amber-300 border-amber-500/30",
  DELETE: "bg-destructive/15 text-destructive border-destructive/30",
};

export function OpenApiExplorer() {
  const { t } = useTranslation();
  const [ops, setOps] = useState<ParsedOperation[]>([]);
  const [loading, setLoading] = useState(true);
  const [search, setSearch] = useState("");
  const [activeTag, setActiveTag] = useState<string>("ALL");
  const [selected, setSelected] = useState<ParsedOperation | null>(null);

  // Try-it state
  const [tryPath, setTryPath] = useState("/meta");
  const [tryToken, setTryToken] = useState("");
  const [tryBody, setTryBody] = useState("");
  const [running, setRunning] = useState(false);
  const [tryResult, setTryResult] = useState<{
    status: number;
    body: string;
  } | null>(null);
  const [copiedCurl, setCopiedCurl] = useState(false);

  useEffect(() => {
    let active = true;
    fetch("/api/open/v1/openapi.yaml", { cache: "no-store" })
      .then((res) => (res.ok ? res.text() : ""))
      .then((yamlText) => {
        if (!active || !yamlText) return;
        const parsed = parseOpenApiYamlOperations(yamlText);
        setOps(parsed);
        if (parsed.length > 0) {
          setSelected(parsed[0]);
          setTryPath(parsed[0].path);
        }
      })
      .catch(() => {})
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

  const tags = useMemo(() => {
    const set = new Set<string>();
    for (const op of ops) set.add(op.tag);
    return ["ALL", ...Array.from(set)];
  }, [ops]);

  const filteredOps = useMemo(() => {
    const q = search.trim().toLowerCase();
    return ops.filter((op) => {
      if (activeTag !== "ALL" && op.tag !== activeTag) return false;
      if (!q) return true;
      return (
        op.path.toLowerCase().includes(q) ||
        op.summary.toLowerCase().includes(q) ||
        op.method.toLowerCase().includes(q) ||
        op.tag.toLowerCase().includes(q)
      );
    });
  }, [ops, activeTag, search]);

  const handleSelect = (op: ParsedOperation) => {
    setSelected(op);
    setTryPath(op.path);
    setTryResult(null);
    setTryBody(
      op.method === "POST" || op.method === "PATCH" || op.method === "PUT"
        ? "{}"
        : "",
    );
  };

  const curlCommand = useMemo(() => {
    const method = selected?.method ?? "GET";
    const origin =
      typeof window !== "undefined"
        ? window.location.origin
        : "https://mail.example.com";
    const tok = tryToken.trim() || "urk_your_api_key_here";
    const parts = [
      `curl -X ${method} "${origin}/api/open/v1${tryPath}"`,
      `  -H "Authorization: Bearer ${tok}"`,
    ];
    if (method !== "GET" && method !== "DELETE" && tryBody.trim()) {
      parts.push(`  -H "Content-Type: application/json"`);
      parts.push(`  -d '${tryBody.trim()}'`);
    }
    return parts.join(" \\\n");
  }, [selected, tryPath, tryToken, tryBody]);

  const handleRunTryIt = async () => {
    if (!selected) return;
    setRunning(true);
    setTryResult(null);
    try {
      const headers: Record<string, string> = {};
      const token = tryToken.trim() || getSessionToken();
      if (token) headers.Authorization = `Bearer ${token}`;
      const hasBody =
        selected.method !== "GET" &&
        selected.method !== "DELETE" &&
        tryBody.trim().length > 0;
      if (hasBody) headers["Content-Type"] = "application/json";

      const res = await fetch(`/api/open/v1${tryPath}`, {
        method: selected.method,
        headers,
        credentials: "same-origin",
        body: hasBody ? tryBody : undefined,
      });
      const text = await res.text();
      let formatted = text;
      try {
        formatted = JSON.stringify(JSON.parse(text), null, 2);
      } catch {
        // Keep raw text (e.g. SAML XML)
      }
      setTryResult({ status: res.status, body: formatted });
    } catch (err: unknown) {
      setTryResult({
        status: 0,
        body: err instanceof Error ? err.message : "Request failed",
      });
    } finally {
      setRunning(false);
    }
  };

  const handleCopyCurl = async () => {
    try {
      await navigator.clipboard.writeText(curlCommand);
      setCopiedCurl(true);
      window.setTimeout(() => setCopiedCurl(false), 2000);
    } catch {
      // Ignore clipboard failure
    }
  };

  return (
    <Card>
      <CardHeader className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 space-y-0">
        <div>
          <CardTitle className="flex items-center gap-2 text-base">
            <Terminal className="h-4 w-4 text-primary" />
            {t("page.open_platform.explorer.title")}
          </CardTitle>
          <CardDescription>
            {t("page.open_platform.explorer.desc")}
          </CardDescription>
        </div>
        <div className="relative w-full sm:w-64">
          <Search className="h-3.5 w-3.5 text-muted-foreground absolute left-2.5 top-2.5" />
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("page.open_platform.explorer.search_placeholder")}
            className="h-8 pl-8 text-xs"
          />
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="flex flex-wrap gap-1.5">
          {tags.map((tag) => (
            <button
              key={tag}
              type="button"
              onClick={() => setActiveTag(tag)}
              className={`px-2.5 py-1 rounded-md text-xs font-medium border transition-colors cursor-pointer ${
                activeTag === tag
                  ? "bg-primary text-primary-foreground border-primary"
                  : "bg-muted/40 text-muted-foreground hover:text-foreground border-transparent"
              }`}
            >
              {tag === "ALL" ? t("page.open_platform.explorer.all_tags") : tag}
            </button>
          ))}
        </div>

        {loading ? (
          <div className="text-xs text-muted-foreground py-6">
            {t("state.loading")}
          </div>
        ) : (
          <div className="grid gap-4 lg:grid-cols-12">
            {/* Endpoint list */}
            <div className="lg:col-span-5 max-h-[420px] overflow-y-auto rounded-md border divide-y">
              {filteredOps.map((op) => {
                const isSelected =
                  selected?.method === op.method && selected?.path === op.path;
                return (
                  <button
                    key={`${op.method}-${op.path}`}
                    type="button"
                    onClick={() => handleSelect(op)}
                    className={`w-full text-left px-3 py-2.5 text-xs transition-colors cursor-pointer flex items-start gap-2 ${
                      isSelected ? "bg-muted" : "hover:bg-muted/40"
                    }`}
                  >
                    <span
                      className={`shrink-0 font-mono text-[10px] font-semibold px-1.5 py-0.5 rounded border ${METHOD_COLORS[op.method]}`}
                    >
                      {op.method}
                    </span>
                    <div className="min-w-0 flex-1">
                      <div className="font-mono truncate text-foreground">
                        {op.path}
                      </div>
                      <div className="text-[11px] text-muted-foreground truncate">
                        {op.summary}
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>

            {/* Detail & Try-it panel */}
            <div className="lg:col-span-7 rounded-md border p-4 space-y-4">
              {selected ? (
                <>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <span
                        className={`font-mono text-xs font-semibold px-2 py-0.5 rounded border ${METHOD_COLORS[selected.method]}`}
                      >
                        {selected.method}
                      </span>
                      <code className="font-mono text-xs font-semibold truncate">
                        /api/open/v1{selected.path}
                      </code>
                    </div>
                    <Badge variant="outline">{selected.tag}</Badge>
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {selected.summary}
                  </p>

                  <div className="grid gap-2 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[11px] font-medium">
                        {t("page.open_platform.explorer.request_path")}
                      </label>
                      <Input
                        value={tryPath}
                        onChange={(e) => setTryPath(e.target.value)}
                        className="h-8 font-mono text-xs"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[11px] font-medium">
                        {t("page.open_platform.explorer.bearer_override")}
                      </label>
                      <Input
                        value={tryToken}
                        onChange={(e) => setTryToken(e.target.value)}
                        placeholder={t(
                          "page.open_platform.explorer.bearer_placeholder",
                        )}
                        className="h-8 font-mono text-xs"
                      />
                    </div>
                  </div>

                  {selected.method !== "GET" &&
                    selected.method !== "DELETE" && (
                      <div className="space-y-1">
                        <label className="text-[11px] font-medium">
                          {t("page.open_platform.explorer.request_body")}
                        </label>
                        <textarea
                          rows={4}
                          value={tryBody}
                          onChange={(e) => setTryBody(e.target.value)}
                          className="w-full rounded-md border bg-background p-2 font-mono text-xs"
                        />
                      </div>
                    )}

                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      type="button"
                      size="sm"
                      className="h-8 gap-1.5 text-xs"
                      disabled={running}
                      onClick={() => void handleRunTryIt()}
                    >
                      <Play className="h-3.5 w-3.5" />
                      {t("page.open_platform.explorer.send_request")}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-8 gap-1.5 text-xs"
                      onClick={() => void handleCopyCurl()}
                    >
                      {copiedCurl ? (
                        <>
                          <Check className="h-3.5 w-3.5 text-emerald-600" />
                          {t("page.open_platform.common.copied")}
                        </>
                      ) : (
                        <>
                          <Copy className="h-3.5 w-3.5" />
                          {t("page.open_platform.explorer.copy_curl")}
                        </>
                      )}
                    </Button>
                  </div>

                  <pre className="overflow-x-auto rounded-md border bg-muted/30 p-2.5 text-[11px] font-mono">
                    <code>{curlCommand}</code>
                  </pre>

                  {tryResult && (
                    <div className="space-y-1.5">
                      <div className="flex items-center gap-2 text-xs">
                        <span className="font-medium">
                          {t("page.open_platform.explorer.response_status")}:
                        </span>
                        <Badge
                          variant={
                            tryResult.status >= 200 && tryResult.status < 300
                              ? "success"
                              : "destructive"
                          }
                        >
                          {tryResult.status}
                        </Badge>
                      </div>
                      <pre className="max-h-56 overflow-auto rounded-md border bg-muted/40 p-2.5 text-[11px] font-mono">
                        <code>{tryResult.body || "(empty)"}</code>
                      </pre>
                    </div>
                  )}
                </>
              ) : (
                <div className="text-xs text-muted-foreground">
                  {t("page.open_platform.explorer.select_hint")}
                </div>
              )}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
