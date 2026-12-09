import { useCallback, useMemo } from "react";
import { useWorkspaceTheme } from "@/features/workspace/workspace-shell";
import { callCapability, getCapabilityProviders } from "./capability-client";

const CALENDAR_SOURCE_CAP = "calendar.source@1";

export interface ExternalCalendarItem {
  id: string;
  source_id: string;
  name: string;
  color?: string;
  read_only?: boolean;
}

export interface ExternalCalendarEvent {
  id: string;
  calendar_id: string;
  source_id: string;
  title: string;
  start_iso: string;
  end_iso: string;
  all_day?: boolean;
  location?: string;
  description?: string;
}

export function useCalendarSources() {
  const workspaceTheme = useWorkspaceTheme();
  const providers = getCapabilityProviders(
    workspaceTheme?.capabilities,
    CALENDAR_SOURCE_CAP,
  );
  const available = providers.length > 0;

  const listCalendars = useCallback(async (): Promise<
    ExternalCalendarItem[]
  > => {
    if (providers.length === 0) return [];
    const results = await Promise.allSettled(
      providers.map(async (provider) => {
        const res = await callCapability<{
          calendars?: ExternalCalendarItem[];
        }>(CALENDAR_SOURCE_CAP, "/calendars", { provider });
        return (res?.calendars ?? []).map((cal) => ({
          ...cal,
          source_id: provider,
        }));
      }),
    );
    return results.flatMap((r) => (r.status === "fulfilled" ? r.value : []));
  }, [providers]);

  const listEvents = useCallback(
    async (params: {
      startIso: string;
      endIso: string;
    }): Promise<ExternalCalendarEvent[]> => {
      if (providers.length === 0) return [];
      const results = await Promise.allSettled(
        providers.map(async (provider) => {
          const res = await callCapability<{
            events?: ExternalCalendarEvent[];
          }>(CALENDAR_SOURCE_CAP, "/events", {
            provider,
            query: { start: params.startIso, end: params.endIso },
          });
          return (res?.events ?? []).map((ev) => ({
            ...ev,
            source_id: provider,
          }));
        }),
      );
      return results.flatMap((r) => (r.status === "fulfilled" ? r.value : []));
    },
    [providers],
  );

  return useMemo(
    () => ({
      available,
      providers,
      listCalendars,
      listEvents,
    }),
    [available, providers, listCalendars, listEvents],
  );
}
