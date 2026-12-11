import { useEffect, useState } from "react";
import type { LucideIcon } from "lucide-react";
import {
  Bell,
  Blocks,
  BookOpen,
  Bot,
  Calendar,
  CheckSquare,
  Code,
  Database,
  FileText,
  Folder,
  Globe,
  Inbox,
  Key,
  Link2,
  Lock,
  Mail,
  MailPlus,
  MessageSquare,
  Plug,
  Puzzle,
  Search,
  Send,
  Settings,
  Shield,
  Sparkles,
  Terminal,
  Users,
  Wand2,
  Zap,
} from "lucide-react";
import { cn } from "@/lib/utils";

const PLUGIN_ICON_MAP: Record<string, LucideIcon> = {
  bell: Bell,
  blocks: Blocks,
  "book-open": BookOpen,
  bot: Bot,
  calendar: Calendar,
  "check-square": CheckSquare,
  code: Code,
  database: Database,
  "file-text": FileText,
  folder: Folder,
  globe: Globe,
  inbox: Inbox,
  key: Key,
  link: Link2,
  "link-2": Link2,
  lock: Lock,
  mail: Mail,
  "mail-plus": MailPlus,
  "message-square": MessageSquare,
  plug: Plug,
  puzzle: Puzzle,
  search: Search,
  send: Send,
  settings: Settings,
  shield: Shield,
  sparkles: Sparkles,
  terminal: Terminal,
  users: Users,
  "wand-2": Wand2,
  wand2: Wand2,
  zap: Zap,
};

export function isSafePluginIconUrl(url?: string | null): url is string {
  if (typeof url !== "string") return false;
  const trimmed = url.trim();
  if (!trimmed.startsWith("/_ext/plugins/")) return false;
  if (
    trimmed.includes("..") ||
    trimmed.includes("\\") ||
    trimmed.includes("//") ||
    /[\s\r\n]/.test(trimmed)
  ) {
    return false;
  }
  return true;
}

export interface PluginIconProps {
  name?: string | null;
  iconUrl?: string | null;
  className?: string;
  "aria-hidden"?: boolean;
}

/**
 * Renders a custom plugin icon image from a same-origin /_ext/plugins/ asset URL,
 * falling back to a Lucide icon for a plugin manifest icon name or Puzzle.
 */
export function PluginIcon({
  name,
  iconUrl,
  className = "h-4 w-4 shrink-0",
  "aria-hidden": ariaHidden = true,
}: PluginIconProps) {
  const safeUrl = isSafePluginIconUrl(iconUrl) ? iconUrl.trim() : null;
  const [imgFailed, setImgFailed] = useState(false);

  useEffect(() => {
    setImgFailed(false);
  }, [safeUrl]);

  if (safeUrl && !imgFailed) {
    return (
      <img
        src={safeUrl}
        alt=""
        aria-hidden={ariaHidden}
        className={cn(className, "object-contain")}
        onError={() => setImgFailed(true)}
      />
    );
  }

  const normalized = typeof name === "string" ? name.trim().toLowerCase() : "";
  const IconComponent = PLUGIN_ICON_MAP[normalized] ?? Puzzle;
  return <IconComponent className={className} aria-hidden={ariaHidden} />;
}
