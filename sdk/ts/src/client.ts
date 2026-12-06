import { UrMailV2Client } from "./v2";

export * from "./v2";

export interface ProblemDetails {
  type: string;
  title: string;
  status: number;
  detail?: string;
  instance?: string;
  code?: string;
  i18n_key?: string;
  i18n_params?: Record<string, unknown>;
  request_id?: string;
}

export class ProblemError extends Error {
  public readonly type: string;
  public readonly title: string;
  public readonly status: number;
  public readonly detail?: string;
  public readonly instance?: string;
  public readonly code?: string;
  public readonly i18nKey?: string;
  public readonly i18nParams?: Record<string, unknown>;
  public readonly requestId?: string;

  constructor(problem: ProblemDetails) {
    const summary = problem.detail
      ? `${problem.status} ${problem.title}: ${problem.detail}`
      : `${problem.status} ${problem.title}`;
    super(summary);
    this.name = "ProblemError";
    this.type = problem.type || "about:blank";
    this.title = problem.title;
    this.status = problem.status;
    this.detail = problem.detail;
    this.instance = problem.instance;
    this.code = problem.code;
    this.i18nKey = problem.i18n_key;
    this.i18nParams = problem.i18n_params;
    this.requestId = problem.request_id;
  }
}

export interface PageInfo {
  next_cursor?: string;
  has_more: boolean;
}

export interface PageParams {
  cursor?: string;
  limit?: number;
}

export interface Page<T> {
  items: T[];
  page_info: PageInfo;
}

export interface ClientOptions {
  baseUrl: string;
  bearerToken?: string;
  fetch?: typeof globalThis.fetch;
  defaultHeaders?: Record<string, string>;
}

export interface RequestOptions {
  idempotencyKey?: string;
  ifMatch?: string;
  headers?: Record<string, string>;
  query?: Record<string, string | number | boolean | undefined>;
  signal?: AbortSignal;
}

export class UrMailClient {
  private readonly baseUrl: string;
  private bearerToken: string;
  private readonly fetchImpl: typeof globalThis.fetch;
  private readonly defaultHeaders: Record<string, string>;
  public readonly v2: UrMailV2Client;

  constructor(options: ClientOptions) {
    const trimmed = options.baseUrl.trim().replace(/\/+$/, "");
    if (!trimmed) {
      throw new Error("urmail: baseUrl is required");
    }
    this.baseUrl = trimmed;
    this.bearerToken = (options.bearerToken ?? "").trim();
    this.fetchImpl = options.fetch ?? globalThis.fetch.bind(globalThis);
    this.defaultHeaders = { ...(options.defaultHeaders ?? {}) };
    this.v2 = new UrMailV2Client(this);
  }

  public setBearerToken(token: string): void {
    this.bearerToken = token.trim();
  }

  public get<T>(path: string, options?: RequestOptions): Promise<T> {
    return this.request<T>("GET", path, undefined, options);
  }

  public post<T>(path: string, body?: unknown, options?: RequestOptions): Promise<T> {
    return this.request<T>("POST", path, body, options);
  }

  public patch<T>(path: string, body?: unknown, options?: RequestOptions): Promise<T> {
    return this.request<T>("PATCH", path, body, options);
  }

  public delete<T>(path: string, options?: RequestOptions): Promise<T> {
    return this.request<T>("DELETE", path, undefined, options);
  }

  public async requestOrigin<T>(
    method: string,
    path: string,
    body?: unknown,
    options?: RequestOptions,
  ): Promise<T> {
    const origin = new URL(this.baseUrl).origin;
    const normalizedPath = path.replace(/^\/+/, "");
    return this.requestAbsolute<T>(method, `${origin}/${normalizedPath}`, body, options);
  }

  public async request<T>(
    method: string,
    path: string,
    body?: unknown,
    options?: RequestOptions,
  ): Promise<T> {
    const normalizedPath = path.replace(/^\/+/, "");
    return this.requestAbsolute<T>(method, `${this.baseUrl}/${normalizedPath}`, body, options);
  }

  private async requestAbsolute<T>(
    method: string,
    baseTargetUrl: string,
    body?: unknown,
    options?: RequestOptions,
  ): Promise<T> {
    let url = baseTargetUrl;

    if (options?.query) {
      const params = new URLSearchParams();
      for (const [k, v] of Object.entries(options.query)) {
        if (v !== undefined) {
          params.set(k, String(v));
        }
      }
      const qs = params.toString();
      if (qs) {
        url += (url.includes("?") ? "&" : "?") + qs;
      }
    }

    const headers: Record<string, string> = {
      Accept: "application/json, application/problem+json",
      ...this.defaultHeaders,
      ...(options?.headers ?? {}),
    };

    if (this.bearerToken) {
      headers["Authorization"] = `Bearer ${this.bearerToken}`;
    }
    if (options?.idempotencyKey?.trim()) {
      headers["Idempotency-Key"] = options.idempotencyKey.trim();
    }
    if (options?.ifMatch?.trim()) {
      headers["If-Match"] = options.ifMatch.trim();
    }

    let serializedBody: string | undefined;
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      serializedBody = JSON.stringify(body);
    }

    const response = await this.fetchImpl(url, {
      method,
      headers,
      body: serializedBody,
      signal: options?.signal,
    });

    const rawText = await response.text();
    if (!response.ok) {
      throw decodeProblemError(response.status, response.statusText, response.headers.get("content-type"), rawText);
    }

    if (!rawText) {
      return undefined as T;
    }
    return JSON.parse(rawText) as T;
  }

  public async *paginate<T>(
    fetchPage: (params: PageParams) => Promise<Page<T>>,
    limit?: number,
  ): AsyncGenerator<T[], void, undefined> {
    let cursor: string | undefined;
    let hasMore = true;

    while (hasMore) {
      const page = await fetchPage({ cursor, limit });
      yield page.items;
      hasMore = Boolean(page.page_info.has_more && page.page_info.next_cursor);
      cursor = page.page_info.next_cursor;
    }
  }

  public async listAll<T>(
    fetchPage: (params: PageParams) => Promise<Page<T>>,
    limit?: number,
  ): Promise<T[]> {
    const all: T[] = [];
    for await (const items of this.paginate(fetchPage, limit)) {
      all.push(...items);
    }
    return all;
  }

  public async getMeta(): Promise<{
    api: string;
    service: string;
    status: string;
    tenant_id?: number;
    user_id?: number;
    auth_type?: string;
    role?: string;
  }> {
    return this.request("GET", "/meta");
  }

  public async listTenants(params?: PageParams): Promise<Page<Record<string, unknown>>> {
    return this.request("GET", "/tenants", undefined, {
      query: {
        cursor: params?.cursor,
        limit: params?.limit,
      },
    });
  }
}

function decodeProblemError(
  status: number,
  statusText: string,
  contentType: string | null,
  rawText: string,
): ProblemError {
  if (
    rawText &&
    contentType &&
    (contentType.includes("application/problem+json") || contentType.includes("application/json"))
  ) {
    try {
      const parsed = JSON.parse(rawText) as Partial<ProblemDetails>;
      if (parsed.title || parsed.type || parsed.code) {
        return new ProblemError({
          type: parsed.type ?? "about:blank",
          title: parsed.title ?? statusText,
          status: parsed.status ?? status,
          detail: parsed.detail,
          instance: parsed.instance,
          code: parsed.code,
          i18n_key: parsed.i18n_key,
          i18n_params: parsed.i18n_params,
          request_id: parsed.request_id,
        });
      }
    } catch {
      // Fallback to generic ProblemError below.
    }
  }

  return new ProblemError({
    type: "about:blank",
    title: statusText || "HTTP Error",
    status,
    detail: rawText || undefined,
  });
}
