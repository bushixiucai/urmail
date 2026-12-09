import { describe, expect, it } from "vitest";
import {
  resolveLocalizedExtensionMeta,
  type ExtensionMetaTranslateFn,
} from "./extension-meta";

describe("resolveLocalizedExtensionMeta", () => {
  it("prefers i18n translation key when it resolves to a non-key value", () => {
    const t: ExtensionMetaTranslateFn = (key) => {
      if (key === "plugin.urmail-ai.name") return "urMail AI 助手";
      if (key === "plugin.urmail-ai.description") return "内置 AI 摘要";
      if (key === "plugin.urmail-ai.readme") return "使用说明";
      return key;
    };

    const result = resolveLocalizedExtensionMeta(
      {
        id: "urmail-ai",
        kind: "plugin",
        name: "Default Name",
        description: "Default Desc",
        readme: "Default Readme",
        i18n: {
          "zh-CN": {
            name: "Manifest ZH Name",
            description: "Manifest ZH Desc",
            readme: "Manifest ZH Readme",
          },
        },
      },
      "zh-CN",
      t,
    );

    expect(result).toEqual({
      name: "urMail AI 助手",
      description: "内置 AI 摘要",
      readme: "使用说明",
    });
  });

  it("ignores raw key or empty defaultValue from t and falls back to exact locale, baseLang, en, manifest, then id", () => {
    const missingT: ExtensionMetaTranslateFn = (_key, opts) =>
      opts?.defaultValue ?? _key;

    const exactLocale = resolveLocalizedExtensionMeta(
      {
        id: "theme-paper",
        kind: "theme",
        name: "Paper",
        i18n: {
          "zh-CN": {
            name: "纸面主题",
            description: "温和纸感",
            readme: "说明",
          },
          zh: { name: "中文基础", description: "基础描述" },
          en: { name: "Paper Theme", description: "Soft paper" },
        },
      },
      "zh-CN",
      missingT,
    );
    expect(exactLocale).toEqual({
      name: "纸面主题",
      description: "温和纸感",
      readme: "说明",
    });

    const baseLangFallback = resolveLocalizedExtensionMeta(
      {
        id: "theme-paper",
        kind: "theme",
        name: "Paper",
        i18n: {
          zh: { name: "中文基础", description: "基础描述" },
          en: {
            name: "Paper Theme",
            description: "Soft paper",
            readme: "EN Readme",
          },
        },
      },
      "zh-TW",
      missingT,
    );
    expect(baseLangFallback).toEqual({
      name: "中文基础",
      description: "基础描述",
      readme: "EN Readme",
    });

    const enFallback = resolveLocalizedExtensionMeta(
      {
        id: "theme-paper",
        kind: "theme",
        name: "Fallback Paper",
        i18n: {
          en: { name: "English Paper" },
        },
      },
      "fr-FR",
      missingT,
    );
    expect(enFallback).toEqual({
      name: "English Paper",
      description: undefined,
      readme: undefined,
    });

    const idFallback = resolveLocalizedExtensionMeta(
      { id: "bare-plugin" },
      "en",
      missingT,
    );
    expect(idFallback).toEqual({
      name: "bare-plugin",
      description: undefined,
      readme: undefined,
    });
  });
});
