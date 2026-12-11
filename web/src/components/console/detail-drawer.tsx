import type { ReactNode } from "react";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { cn } from "@/lib/utils";

type DrawerWidth = "md" | "lg" | "xl";

const widthClasses: Record<DrawerWidth, string> = {
  md: "sm:max-w-md",
  lg: "sm:max-w-lg",
  xl: "sm:max-w-2xl",
};

interface DetailDrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: ReactNode;
  description?: ReactNode;
  width?: DrawerWidth;
  footer?: ReactNode;
  children: ReactNode;
  className?: string;
}

export function DetailDrawer({
  open,
  onOpenChange,
  title,
  description,
  width = "lg",
  footer,
  children,
  className,
}: DetailDrawerProps) {
  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side="right"
        className={cn(
          "w-full p-0 flex flex-col gap-0 bg-[var(--console-surface,var(--card))] border-l border-[var(--console-border,var(--border))] shadow-[var(--console-shadow-drawer,none)]",
          widthClasses[width],
          className,
        )}
      >
        <SheetHeader className="sticky top-0 z-10 px-6 py-4 border-b border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))] shrink-0 text-left">
          <SheetTitle className="text-base font-semibold tracking-tight text-foreground pr-6">
            {title}
          </SheetTitle>
          {description && (
            <SheetDescription className="text-xs text-muted-foreground">
              {description}
            </SheetDescription>
          )}
        </SheetHeader>
        <div className="flex-1 overflow-y-auto px-6 py-5">{children}</div>
        {footer && (
          <div className="px-6 py-3.5 border-t border-[var(--console-border,var(--border))] bg-muted/25 shrink-0 flex flex-wrap items-center justify-end gap-2">
            {footer}
          </div>
        )}
      </SheetContent>
    </Sheet>
  );
}
