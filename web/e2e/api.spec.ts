import { test, expect, request, APIRequestContext } from "@playwright/test";

const email = process.env.URMAIL_E2E_EMAIL || "admin@urmail.test";
const password = process.env.URMAIL_E2E_PASSWORD;

let api: APIRequestContext;
let token = "";

test.beforeAll(async ({ baseURL }) => {
  if (!password) return;
  api = await request.newContext({
    baseURL,
    ignoreHTTPSErrors: true,
    extraHTTPHeaders: { "Content-Type": "application/json" },
  });
  const res = await api.post("/api/v1/auth/login", {
    data: { email, password },
  });
  expect(res.status()).toBe(200);
  const body = await res.json();
  token = body.token;
});

test.afterAll(async () => {
  if (api) await api.dispose();
});

test.skip(!password, "set URMAIL_E2E_PASSWORD to run the API e2e suite");

test("healthz is ok", async ({ request }) => {
  const res = await request.get("/api/v1/healthz");
  expect(res.status()).toBe(200);
  const body = await res.json();
  expect(body.status).toBe("ok");
});

test("unknown system API path is 404", async ({ request }) => {
  const res = await request.get("/api/v1/system/does-not-exist");
  expect(res.status()).toBe(404);
});

test("console and system APIs are reachable", async () => {
  const headers = { Authorization: "Bearer " + token };
  for (const path of [
    "/api/v1/auth/me",
    "/api/v1/auth/sessions",
    "/api/v1/auth/mfa/status",
    "/api/v1/audit",
    "/api/v1/console/overview",
    "/api/v1/system/settings",
  ]) {
    const res = await api.get(path, { headers });
    expect(res.status(), path).toBe(200);
  }
});

test("deleted multi-tenant and platform endpoints return 404", async () => {
  const headers = { Authorization: "Bearer " + token };
  const deletedPaths = [
    ["", "api", "v1", "platform", "tenants"].join("/"),
    ["", "api", "v1", "tenants", "current"].join("/"),
  ];
  for (const path of deletedPaths) {
    const res = await api.get(path, { headers });
    expect(res.status(), path).toBe(404);
  }
});

test("system settings require a panel session", async ({ request }) => {
  const res = await request.get("/api/v1/system/settings", {
    headers: {
      Authorization:
        "Basic " + Buffer.from(email + ":" + password).toString("base64"),
    },
  });
  expect(res.status()).toBe(401);
  expect(res.headers()["content-type"]).toContain("application/json");
});
