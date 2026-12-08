import { useState } from "react";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { JsonSchemaForm } from "./json-schema-form";

const telegramPolicySchema = {
  type: "object",
  properties: {
    content_policy: {
      type: "string",
      title: "Content Delivery Policy",
      enum: ["notify_only", "summary", "full_body", "allow_send"],
      default: "notify_only",
    },
    admin_chat_ids: {
      type: "array",
      title: "Admin Group Chat IDs",
      items: { type: "integer" },
      default: [],
    },
    default_filters: {
      type: "object",
      title: "Default Notification Filters",
      properties: {
        senders: {
          type: "array",
          title: "Allowed Senders or @Domains",
          items: { type: "string" },
          default: [],
        },
        folders: {
          type: "array",
          title: "Extra Monitored Folders",
          items: { type: "string" },
          default: [],
        },
      },
    },
    notify_anomalous_logins: {
      type: "boolean",
      title: "Notify Anomalous Logins",
      default: true,
    },
  },
};

describe("JsonSchemaForm", () => {
  it("parses integer and string arrays and nested object fields without stringifying", () => {
    let latest: Record<string, unknown> = {};

    function Harness() {
      const [val, setVal] = useState<Record<string, unknown>>({});
      return (
        <JsonSchemaForm
          schema={telegramPolicySchema}
          value={val}
          onChange={(next) => {
            latest = next;
            setVal(next);
          }}
        />
      );
    }

    render(<Harness />);

    const chatInput = screen.getByLabelText("Admin Group Chat IDs");
    fireEvent.change(chatInput, {
      target: { value: "5131924767, -100123456" },
    });
    fireEvent.keyDown(chatInput, { key: "Enter" });
    expect(latest.admin_chat_ids).toEqual([5131924767, -100123456]);

    const sendersInput = screen.getByLabelText("Allowed Senders or @Domains");
    fireEvent.change(sendersInput, {
      target: { value: "alice@example.com, @example.com" },
    });
    fireEvent.keyDown(sendersInput, { key: "Enter" });
    expect(latest.default_filters).toEqual({
      senders: ["alice@example.com", "@example.com"],
    });

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.use_json_editor"),
    );
    const textarea = screen.getByRole("textbox") as HTMLTextAreaElement;
    expect(JSON.parse(textarea.value)).toEqual({
      admin_chat_ids: [5131924767, -100123456],
      default_filters: {
        senders: ["alice@example.com", "@example.com"],
      },
    });
  });

  it("masks configured password fields and supports replace and clear", () => {
    let latest: Record<string, unknown> = {};
    const secretSchema = {
      type: "object",
      properties: {
        bot_token: {
          type: "string",
          title: "Bot Token",
          format: "password",
        },
      },
    };

    function Harness() {
      const [val, setVal] = useState<Record<string, unknown>>({
        bot_token: "********",
      });
      return (
        <JsonSchemaForm
          schema={secretSchema}
          value={val}
          onChange={(next) => {
            latest = next;
            setVal(next);
          }}
        />
      );
    }

    render(<Harness />);

    expect(
      screen.getByText("page.open_platform.plugins.secret_configured"),
    ).toBeTruthy();
    const input = screen.getByLabelText("Bot Token") as HTMLInputElement;
    expect(input.type).toBe("password");
    expect(input.value).toBe("");
    expect(input.placeholder).toBe(
      "page.open_platform.plugins.secret_keep_placeholder",
    );

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.secret_clear"),
    );
    expect(latest.bot_token).toBe("");
    expect(
      screen.queryByText("page.open_platform.plugins.secret_configured"),
    ).toBeNull();

    fireEvent.click(
      screen.getByText("page.open_platform.plugins.secret_keep_existing"),
    );
    expect(latest.bot_token).toBe("********");

    fireEvent.change(input, { target: { value: "new-secret-123" } });
    expect(latest.bot_token).toBe("new-secret-123");
  });
});
