import { memo, useState, type KeyboardEvent, type PointerEvent } from "react";
import { ChevronDown } from "lucide-react";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { cn } from "@/lib/utils";

export interface TaskStatusOption {
  value: string;
  label: string;
}

interface TaskStatusSelectProps {
  value: string;
  options: TaskStatusOption[];
  onValueChange: (value: string) => void;
  triggerClassName?: string;
  contentClassName?: string;
  testId?: string;
}

/**
 * 与 `SelectTrigger`（components/ui/select.tsx）保持一致的类名。
 * 仅用于占位按钮；真正的 Radix Select 在首次交互时才挂载。
 */
const TRIGGER_BASE =
  "flex h-9 w-full items-center justify-between gap-2 rounded-md border border-input bg-background px-3 py-1.5 text-sm shadow-sm transition-colors placeholder:text-muted-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 [&>span]:line-clamp-1";

const OPEN_KEYS = new Set([" ", "Enter", "ArrowDown", "ArrowUp"]);

/**
 * 长列表（几百行）里每行一个 Radix Select 代价很高：即使关闭，Radix 也会把
 * 全部 SelectItem 渲染进一个游离的 DocumentFragment（React portal 会给它挂
 * 一整套事件监听）。这里在用户第一次点击 / 按键之前只渲染一个外观完全一致的
 * 占位触发器，交互后才换成真正的 Select（并直接展开）。
 */
function TaskStatusSelectImpl({
  value,
  options,
  onValueChange,
  triggerClassName,
  contentClassName,
  testId,
}: TaskStatusSelectProps) {
  const [activated, setActivated] = useState(false);

  if (activated) {
    return (
      <Select defaultOpen value={value} onValueChange={onValueChange}>
        <SelectTrigger data-testid={testId} className={triggerClassName}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent className={contentClassName}>
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    );
  }

  const current = options.find((option) => option.value === value);
  return (
    <button
      type="button"
      role="combobox"
      aria-expanded="false"
      aria-autocomplete="none"
      aria-haspopup="listbox"
      dir="ltr"
      data-state="closed"
      data-testid={testId}
      className={cn(TRIGGER_BASE, triggerClassName)}
      onPointerDown={(event: PointerEvent<HTMLButtonElement>) => {
        if (event.button !== 0 || event.ctrlKey) return;
        event.preventDefault();
        setActivated(true);
      }}
      onClick={() => setActivated(true)}
      onKeyDown={(event: KeyboardEvent<HTMLButtonElement>) => {
        if (!OPEN_KEYS.has(event.key)) return;
        event.preventDefault();
        setActivated(true);
      }}
    >
      <span style={{ pointerEvents: "none" }}>{current?.label}</span>
      <ChevronDown className="h-4 w-4 shrink-0 opacity-60" aria-hidden="true" />
    </button>
  );
}

export const TaskStatusSelect = memo(TaskStatusSelectImpl);
