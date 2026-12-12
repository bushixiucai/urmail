import { Bell } from "lucide-react";
import { useTranslation } from "react-i18next";

/** The reminders[] entry of a declarative manifest (as authored). */
export interface DeclarativeReminderDecl {
  id: string;
  collection: string;
  date_field: string;
  lead: string;
  title_template: string;
  notify: string;
  notification_type?: string;
}

/** Reads the well-formed reminders out of a pasted manifest; never throws. */
export function parseReminders(doc: unknown): DeclarativeReminderDecl[] {
  if (!doc || typeof doc !== "object") return [];
  const list = (doc as { reminders?: unknown }).reminders;
  if (!Array.isArray(list)) return [];
  const out: DeclarativeReminderDecl[] = [];
  for (const r of list) {
    if (!r || typeof r !== "object") continue;
    const o = r as Record<string, unknown>;
    if (typeof o.id !== "string" || typeof o.collection !== "string") continue;
    out.push({
      id: o.id,
      collection: o.collection,
      date_field: typeof o.date_field === "string" ? o.date_field : "",
      lead: typeof o.lead === "string" ? o.lead : "",
      title_template:
        typeof o.title_template === "string" ? o.title_template : "",
      notify: typeof o.notify === "string" ? o.notify : "",
      notification_type:
        typeof o.notification_type === "string" && o.notification_type
          ? o.notification_type
          : undefined,
    });
  }
  return out;
}

const LEAD = /^(\d+)([mhd])$/;
const LEAD_KEY = {
  m: "declarative_app.reminders.lead_minutes",
  h: "declarative_app.reminders.lead_hours",
  d: "declarative_app.reminders.lead_days",
} as const;

/**
 * Due-date reminders a declarative app asks the platform to raise. Shown in
 * the import preview so an operator sees who gets notified, and when, before
 * approving the app.
 */
export function ReminderList({
  reminders,
}: {
  reminders: DeclarativeReminderDecl[];
}) {
  const { t } = useTranslation();
  if (reminders.length === 0) return null;
  return (
    <section data-testid="declarative-reminders" className="space-y-1.5">
      <h3 className="flex items-center gap-1.5 text-xs font-semibold">
        <Bell className="h-3.5 w-3.5" aria-hidden="true" />
        {t("declarative_app.reminders.title", { count: reminders.length })}
      </h3>
      <ul className="space-y-2">
        {reminders.map((r) => {
          const m = LEAD.exec(r.lead);
          const lead = m
            ? t(LEAD_KEY[m[2] as keyof typeof LEAD_KEY], {
                count: Number(m[1]),
              })
            : r.lead;
          return (
            <li
              key={r.id}
              className="space-y-0.5 rounded-md border p-2 text-xs"
              data-reminder={r.id}
            >
              <p className="font-mono font-semibold">{r.id}</p>
              <p>
                {t("declarative_app.reminders.rule", {
                  lead,
                  target: `${r.collection}.${r.date_field}`,
                })}
              </p>
              <p className="text-muted-foreground">
                {r.notify === "scoped"
                  ? t("declarative_app.reminders.notify_scoped")
                  : t("declarative_app.reminders.notify_owner")}
              </p>
              <p className="text-muted-foreground">
                {t("declarative_app.reminders.type")}:{" "}
                <code className="font-mono">
                  {r.notification_type ?? `reminder.${r.id}`}
                </code>
              </p>
              <p className="text-muted-foreground">
                {t("declarative_app.reminders.template")}:{" "}
                <span>{r.title_template}</span>
              </p>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
