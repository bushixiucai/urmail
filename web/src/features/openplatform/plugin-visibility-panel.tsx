import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Eye, Plus, Save, X } from "lucide-react";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { cn } from "@/lib/utils";

export type PluginVisibilityMode =
  "all" | "domains" | "departments" | "groups" | "custom";

export interface PluginVisibilityPolicy {
  plugin_id?: string;
  visibility_mode: PluginVisibilityMode;
  target_ids?: string[];
}

export interface PluginVisibilityPanelProps {
  pluginId: string;
  pluginName?: string;
  canWrite?: boolean;
  onSaved?: (policy: PluginVisibilityPolicy) => void;
  className?: string;
}

const VISIBILITY_MODES: PluginVisibilityMode[] = [
  "all",
  "domains",
  "departments",
  "groups",
  "custom",
];

function normalizeVisibilityMode(raw: unknown): PluginVisibilityMode {
  if (
    raw === "all" ||
    raw === "domains" ||
    raw === "departments" ||
    raw === "groups" ||
    raw === "custom"
  ) {
    return raw;
  }
  return "all";
}

function parseTargetIdsInput(raw: string): string[] {
  return raw
    .split(/[\s,]+/)
    .map((item) => item.trim())
    .filter(Boolean);
}

export function PluginVisibilityPanel({
  pluginId,
  pluginName,
  canWrite = true,
  onSaved,
  className,
}: PluginVisibilityPanelProps) {
  const { t } = useTranslation();
  const tRef = useRef(t);
  tRef.current = t;
  const formatError = useApiErrorMessage();
  const formatErrorRef = useRef(formatError);
  formatErrorRef.current = formatError;

  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [mode, setMode] = useState<PluginVisibilityMode>("all");
  const [targetIds, setTargetIds] = useState<string[]>([]);
  const [draftTarget, setDraftTarget] = useState("");

  const loadPolicy = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const res = await request<PluginVisibilityPolicy>(
        `/api/v1/plugins/${encodeURIComponent(pluginId)}/visibility`,
        { cache: "no-store" },
      );
      setMode(normalizeVisibilityMode(res?.visibility_mode));
      setTargetIds(
        Array.isArray(res?.target_ids)
          ? res.target_ids.map((id) => String(id).trim()).filter(Boolean)
          : [],
      );
    } catch (err) {
      setLoadError(
        formatErrorRef.current(err) ||
          tRef.current("page.open_platform.plugins.visibility_load_error"),
      );
    } finally {
      setLoading(false);
    }
  }, [pluginId]);

  useEffect(() => {
    void loadPolicy();
  }, [loadPolicy]);

  const handleAddTargets = () => {
    const parsed = parseTargetIdsInput(draftTarget);
    if (parsed.length === 0) return;
    setTargetIds((prev) => {
      const seen = new Set(prev);
      const next = [...prev];
      for (const id of parsed) {
        if (!seen.has(id)) {
          seen.add(id);
          next.push(id);
        }
      }
      return next;
    });
    setDraftTarget("");
  };

  const handleRemoveTarget = (targetId: string) => {
    setTargetIds((prev) => prev.filter((item) => item !== targetId));
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (!canWrite) return;
    setSaving(true);
    try {
      const pendingTargets = parseTargetIdsInput(draftTarget);
      const mergedTargets =
        mode === "all"
          ? []
          : Array.from(new Set([...targetIds, ...pendingTargets]));

      if (pendingTargets.length > 0 && mode !== "all") {
        setTargetIds(mergedTargets);
        setDraftTarget("");
      }

      const saved = await request<PluginVisibilityPolicy>(
        `/api/v1/plugins/${encodeURIComponent(pluginId)}/visibility`,
        {
          method: "PUT",
          body: {
            visibility_mode: mode,
            target_ids: mergedTargets,
          },
        },
      );

      const resolvedPolicy: PluginVisibilityPolicy = {
        plugin_id: saved?.plugin_id ?? pluginId,
        visibility_mode: normalizeVisibilityMode(
          saved?.visibility_mode ?? mode,
        ),
        target_ids: Array.isArray(saved?.target_ids)
          ? saved.target_ids
          : mergedTargets,
      };
      setMode(resolvedPolicy.visibility_mode);
      setTargetIds(resolvedPolicy.target_ids ?? []);
      toast.success(t("page.open_platform.plugins.visibility_saved"));
      onSaved?.(resolvedPolicy);
    } catch (err) {
      toast.error(
        formatErrorRef.current(err) ||
          t("page.open_platform.plugins.visibility_save_error"),
      );
    } finally {
      setSaving(false);
    }
  };

  return (
    <Card
      data-testid={`plugin-visibility-panel-${pluginId}`}
      className={cn("border-border", className)}
    >
      <CardHeader className="space-y-1">
        <CardTitle className="flex items-center gap-2 text-base">
          <Eye className="h-4 w-4 text-primary" />
          {t("page.open_platform.plugins.visibility_title")}
        </CardTitle>
        <CardDescription>
          {t("page.open_platform.plugins.visibility_desc", {
            name: pluginName || pluginId,
          })}
        </CardDescription>
      </CardHeader>

      {loading ? (
        <CardContent
          className="space-y-3"
          data-testid="plugin-visibility-loading"
        >
          <Skeleton className="h-9 w-64" />
          <Skeleton className="h-9 w-full" />
        </CardContent>
      ) : loadError ? (
        <CardContent className="space-y-3">
          <p className="text-sm text-destructive">{loadError}</p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void loadPolicy()}
          >
            {t("page.open_platform.plugins.visibility_retry")}
          </Button>
        </CardContent>
      ) : (
        <form onSubmit={handleSubmit}>
          <CardContent className="space-y-4">
            <div className="space-y-1.5">
              <label
                htmlFor={`visibility-mode-${pluginId}`}
                className="text-xs font-medium text-foreground"
              >
                {t("page.open_platform.plugins.visibility_mode_label")}
              </label>
              <Select
                value={mode}
                disabled={!canWrite}
                onValueChange={(value) =>
                  setMode(normalizeVisibilityMode(value))
                }
              >
                <SelectTrigger
                  id={`visibility-mode-${pluginId}`}
                  data-testid="plugin-visibility-mode-select"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {VISIBILITY_MODES.map((item) => (
                    <SelectItem
                      key={item}
                      value={item}
                      data-testid={`plugin-visibility-mode-option-${item}`}
                    >
                      {t(`page.open_platform.plugins.visibility_mode.${item}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">
                {t(`page.open_platform.plugins.visibility_mode_hint.${mode}`)}
              </p>
            </div>

            {mode !== "all" && (
              <div className="space-y-2">
                <label
                  htmlFor={`visibility-targets-${pluginId}`}
                  className="text-xs font-medium text-foreground"
                >
                  {t("page.open_platform.plugins.visibility_targets_label")}
                </label>
                <div className="flex gap-2">
                  <Input
                    id={`visibility-targets-${pluginId}`}
                    value={draftTarget}
                    disabled={!canWrite}
                    onChange={(e) => setDraftTarget(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        handleAddTargets();
                      }
                    }}
                    placeholder={t(
                      "page.open_platform.plugins.visibility_targets_placeholder",
                    )}
                    data-testid="plugin-visibility-targets-input"
                  />
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={!canWrite}
                    onClick={handleAddTargets}
                    data-testid="plugin-visibility-add-target-btn"
                  >
                    <Plus className="mr-1 h-4 w-4" />
                    {t("page.open_platform.plugins.visibility_add_target")}
                  </Button>
                </div>

                {targetIds.length > 0 ? (
                  <div
                    data-testid="plugin-visibility-target-list"
                    className="flex flex-wrap gap-1.5 pt-1"
                  >
                    {targetIds.map((targetId) => (
                      <Badge
                        key={targetId}
                        variant="secondary"
                        className="gap-1 font-mono text-xs"
                      >
                        <span>{targetId}</span>
                        {canWrite && (
                          <button
                            type="button"
                            onClick={() => handleRemoveTarget(targetId)}
                            aria-label={t(
                              "page.open_platform.plugins.visibility_remove_target",
                              { targetId },
                            )}
                            data-testid={`plugin-visibility-remove-${targetId}`}
                            className="rounded-sm text-muted-foreground hover:text-foreground"
                          >
                            <X className="h-3 w-3" />
                          </button>
                        )}
                      </Badge>
                    ))}
                  </div>
                ) : (
                  <p className="text-xs text-muted-foreground">
                    {t("page.open_platform.plugins.visibility_targets_empty")}
                  </p>
                )}
              </div>
            )}
          </CardContent>

          {canWrite && (
            <CardFooter className="justify-end border-t border-border pt-4">
              <Button
                type="submit"
                size="sm"
                disabled={saving}
                data-testid="plugin-visibility-save-btn"
              >
                <Save className="mr-1.5 h-4 w-4" />
                {saving
                  ? t("page.open_platform.plugins.visibility_saving")
                  : t("page.open_platform.plugins.visibility_save")}
              </Button>
            </CardFooter>
          )}
        </form>
      )}
    </Card>
  );
}
