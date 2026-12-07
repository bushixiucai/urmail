import { useParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Blocks, CheckSquare, FileText } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

export function WorkspaceTasksPlaceholder() {
  const { t } = useTranslation();
  return (
    <div
      data-testid="workspace-tasks-view"
      className="flex flex-1 items-center justify-center p-6"
    >
      <Card className="w-full max-w-md border-border">
        <CardHeader className="space-y-2 text-center">
          <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-lg bg-muted text-foreground">
            <CheckSquare className="h-5 w-5" />
          </div>
          <div className="flex justify-center">
            <Badge variant="secondary">
              {t("workspace.tasks.ready_badge")}
            </Badge>
          </div>
          <CardTitle>{t("workspace.tasks.title")}</CardTitle>
          <CardDescription>{t("workspace.tasks.desc")}</CardDescription>
        </CardHeader>
      </Card>
    </div>
  );
}

export function WorkspaceNotesPlaceholder() {
  const { t } = useTranslation();
  return (
    <div
      data-testid="workspace-notes-view"
      className="flex flex-1 items-center justify-center p-6"
    >
      <Card className="w-full max-w-md border-border">
        <CardHeader className="space-y-2 text-center">
          <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-lg bg-muted text-foreground">
            <FileText className="h-5 w-5" />
          </div>
          <div className="flex justify-center">
            <Badge variant="secondary">
              {t("workspace.notes.ready_badge")}
            </Badge>
          </div>
          <CardTitle>{t("workspace.notes.title")}</CardTitle>
          <CardDescription>{t("workspace.notes.desc")}</CardDescription>
        </CardHeader>
      </Card>
    </div>
  );
}

export function WorkspaceAppsPlaceholder() {
  const { t } = useTranslation();
  const { pluginId } = useParams<{ pluginId?: string }>();
  return (
    <div
      data-testid="workspace-apps-view"
      className="flex flex-1 items-center justify-center p-6"
    >
      <Card className="w-full max-w-md border-border">
        <CardHeader className="space-y-2 text-center">
          <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-lg bg-muted text-foreground">
            <Blocks className="h-5 w-5" />
          </div>
          <div className="flex justify-center">
            <Badge variant="secondary">
              {t("workspace.apps.ready_badge")}
            </Badge>
          </div>
          <CardTitle>{t("workspace.apps.title")}</CardTitle>
          <CardDescription>{t("workspace.apps.desc")}</CardDescription>
        </CardHeader>
        {pluginId && (
          <CardContent className="text-center text-xs font-mono text-muted-foreground">
            {t("workspace.apps.plugin_label", { pluginId })}
          </CardContent>
        )}
      </Card>
    </div>
  );
}
