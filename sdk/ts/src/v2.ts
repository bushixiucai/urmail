import type { RequestOptions } from "./client";

export interface OAuthAuthorizationServerMetadata {
  issuer: string;
  authorization_endpoint: string;
  token_endpoint: string;
  revocation_endpoint?: string;
  registration_endpoint?: string;
  device_authorization_endpoint: string;
  response_types_supported: string[];
  grant_types_supported: string[];
  code_challenge_methods_supported?: string[];
  token_endpoint_auth_methods_supported?: string[];
  scopes_supported?: string[];
}

export interface OAuthProtectedResourceMetadata {
  resource: string;
  authorization_servers: string[];
  bearer_methods_supported: string[];
  scopes_supported?: string[];
}

export interface OAuthDeviceCodeRequest {
  client_id: string;
  scope?: string;
}

export interface OAuthDeviceCodeResponse {
  device_code: string;
  user_code: string;
  verification_uri: string;
  verification_uri_complete?: string;
  expires_in: number;
  interval: number;
}

export interface OAuthDeviceApproveRequest {
  user_code: string;
  approved?: boolean;
}

export interface OAuthDeviceApproveResponse {
  status: "pending" | "approved" | "denied" | "expired";
  user_code: string;
  client_id: string;
}

export type LinkedAccountProvider =
  | "local_dovecot"
  | "gmail"
  | "msgraph"
  | "generic_imap_smtp";

export type LinkedAccountStatus = "active" | "disabled" | "error" | "revoked";

export interface LinkedAccount {
  id: number;
  account_profile_id: number;
  provider: LinkedAccountProvider;
  email_address: string;
  local_mailbox_id?: number;
  imap_host?: string;
  imap_port?: number;
  smtp_host?: string;
  smtp_port?: number;
  sync_window_days: number;
  ai_consent_granted: boolean;
  admin_disabled?: boolean;
  status: LinkedAccountStatus;
  last_sync_at?: string;
  last_error?: string;
  created_at: string;
  updated_at: string;
}

export interface LinkedAccountListResponse {
  items: LinkedAccount[];
}

export interface CreateLinkedAccountRequest {
  provider: Exclude<LinkedAccountProvider, "local_dovecot">;
  email_address: string;
  imap_host?: string;
  imap_port?: number;
  smtp_host?: string;
  smtp_port?: number;
  username?: string;
  password?: string;
  oauth_authorization_code?: string;
  sync_window_days?: number;
  ai_consent_granted?: boolean;
}

export type ExternalOAuthProvider = "gmail" | "msgraph";

export interface ExternalOAuthApp {
  id: number;
  provider: ExternalOAuthProvider;
  client_id: string;
  enabled: boolean;
  redirect_uri: string;
  created_at: string;
  updated_at: string;
}

export interface ExternalOAuthAppListResponse {
  items: ExternalOAuthApp[];
}

export interface UpsertExternalOAuthAppRequest {
  provider: ExternalOAuthProvider;
  client_id: string;
  client_secret: string;
  enabled?: boolean;
  redirect_uri?: string;
}

// --- Client BFF (/api/client/v1) types ---

export interface ClientSyncDeltaQuery {
  cursor?: string;
  limit?: number;
  account_id?: number;
  folder?: string;
}

export interface AccountSyncState {
  linked_account_id: number;
  provider: string;
  display_address?: string;
  reset_required: boolean;
  reset_reason?: string;
}

export interface ClientSyncChangeItem {
  linked_account_id: number;
  provider: string;
  message_id: string;
  folder: string;
  uid?: number;
  modseq: number;
  subject?: string;
  from?: string;
  snippet?: string;
  flags?: string[];
  deleted: boolean;
  received_at: string;
}

export interface ClientSyncDeltaResponse {
  account_profile_id: number;
  cursor?: string;
  next_cursor: string;
  has_more: boolean;
  reset_required: boolean;
  accounts: AccountSyncState[];
  changes: ClientSyncChangeItem[];
  server_time: string;
}

export interface ClientSyncBatchOperation {
  op_id: string;
  linked_account_id: number;
  message_id: string;
  action: string;
  target_folder?: string;
  expected_modseq?: number;
  client_ts?: string;
}

export interface ClientSyncBatchRequest {
  account_profile_id?: number;
  operations: ClientSyncBatchOperation[];
}

export interface ClientSyncBatchOperationResult {
  op_id: string;
  status: string;
  server_modseq?: number;
  server_folder?: string;
  server_flags?: string[];
  error_code?: string;
  detail?: string;
}

export interface ClientSyncBatchResponse {
  account_profile_id: number;
  applied: number;
  results: ClientSyncBatchOperationResult[];
  next_cursor?: string;
}

export interface ClientEventsTicketRequest {
  transport?: string;
  account_profile_id?: number;
}

export interface ClientEventsTicketResponse {
  ticket: string;
  expires_in: number;
  expires_at: string;
  transport: string;
  origin: string;
}

export interface ClientRegisterDeviceRequest {
  account_profile_id?: number;
  device_id: string;
  platform: string;
  device_name?: string;
  app_version?: string;
  push_provider: string;
  push_token?: string;
  endpoint_url?: string;
}

export interface ClientDeviceRegistration {
  account_profile_id: number;
  device_id: string;
  platform: string;
  device_name?: string;
  app_version?: string;
  push_provider: string;
  registered_at: string;
}

export interface ClientV2Transport {
  request<T>(method: string, path: string, body?: unknown, options?: RequestOptions): Promise<T>;
  requestOrigin<T>(method: string, path: string, body?: unknown, options?: RequestOptions): Promise<T>;
}

export class UrMailV2Client {
  private readonly transport: ClientV2Transport;

  constructor(transport: ClientV2Transport) {
    this.transport = transport;
  }

  public getOAuthAuthorizationServerMetadata(
    options?: RequestOptions,
  ): Promise<OAuthAuthorizationServerMetadata> {
    return this.transport.requestOrigin("GET", "/.well-known/oauth-authorization-server", undefined, options);
  }

  public getOAuthProtectedResourceMetadata(
    options?: RequestOptions,
  ): Promise<OAuthProtectedResourceMetadata> {
    return this.transport.requestOrigin("GET", "/.well-known/oauth-protected-resource", undefined, options);
  }

  public requestDeviceCode(
    body: OAuthDeviceCodeRequest,
    options?: RequestOptions,
  ): Promise<OAuthDeviceCodeResponse> {
    return this.transport.request("POST", "/oauth/device/code", body, options);
  }

  public approveDeviceCode(
    body: OAuthDeviceApproveRequest,
    options?: RequestOptions,
  ): Promise<OAuthDeviceApproveResponse> {
    return this.transport.request("POST", "/oauth/device/approve", body, options);
  }

  public revokeOAuthDevice(deviceId: string, options?: RequestOptions): Promise<void> {
    return this.transport.request("DELETE", `/oauth/devices/${encodeURIComponent(deviceId)}`, undefined, options);
  }

  public listLinkedAccounts(options?: RequestOptions): Promise<LinkedAccountListResponse> {
    return this.transport.request("GET", "/profile/linked-accounts", undefined, options);
  }

  public createLinkedAccount(
    body: CreateLinkedAccountRequest,
    options?: RequestOptions,
  ): Promise<LinkedAccount> {
    return this.transport.request("POST", "/profile/linked-accounts", body, options);
  }

  public listExternalOAuthApps(options?: RequestOptions): Promise<ExternalOAuthAppListResponse> {
    return this.transport.request("GET", "/admin/external-oauth-apps", undefined, options);
  }

  public upsertExternalOAuthApp(
    body: UpsertExternalOAuthAppRequest,
    options?: RequestOptions,
  ): Promise<ExternalOAuthApp> {
    return this.transport.request("PUT", "/admin/external-oauth-apps", body, options);
  }

  public getClientSyncDelta(
    query?: ClientSyncDeltaQuery,
    options?: RequestOptions,
  ): Promise<ClientSyncDeltaResponse> {
    return this.transport.requestOrigin("GET", "/api/client/v1/sync/delta", undefined, {
      ...options,
      query: {
        ...options?.query,
        cursor: query?.cursor,
        limit: query?.limit,
        account_id: query?.account_id,
        folder: query?.folder,
      },
    });
  }

  public applyClientSyncBatch(
    body: ClientSyncBatchRequest,
    idempotencyKey: string,
    options?: RequestOptions,
  ): Promise<ClientSyncBatchResponse> {
    return this.transport.requestOrigin("POST", "/api/client/v1/sync/batch", body, {
      ...options,
      idempotencyKey,
    });
  }

  public createClientEventsTicket(
    body?: ClientEventsTicketRequest,
    options?: RequestOptions,
  ): Promise<ClientEventsTicketResponse> {
    return this.transport.requestOrigin("POST", "/api/client/v1/events/ticket", body ?? {}, options);
  }

  public registerClientDevice(
    body: ClientRegisterDeviceRequest,
    options?: RequestOptions,
  ): Promise<ClientDeviceRegistration> {
    return this.transport.requestOrigin("POST", "/api/client/v1/devices", body, options);
  }

  public deleteClientDevice(deviceId: string, options?: RequestOptions): Promise<void> {
    return this.transport.requestOrigin(
      "DELETE",
      `/api/client/v1/devices/${encodeURIComponent(deviceId)}`,
      undefined,
      options,
    );
  }
}
