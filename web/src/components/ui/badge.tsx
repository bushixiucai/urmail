import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

export const badgeVariants = cva(
  "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs font-medium transition-colors whitespace-nowrap",
  {
    variants: {
      variant: {
        default: "border-transparent bg-primary text-primary-foreground",
        secondary: "border-transparent bg-secondary text-secondary-foreground",
        outline: "border-border bg-transparent text-foreground",
        success:
          "border-[var(--vellum-success-border)] bg-[var(--vellum-success-fill)] text-[var(--vellum-success-text)]",
        warning:
          "border-[var(--vellum-warning-border)] bg-[var(--vellum-warning-fill)] text-[var(--vellum-warning-text)]",
        destructive:
          "border-[var(--vellum-danger-border)] bg-[var(--vellum-danger-fill)] text-[var(--vellum-danger-text)]",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  },
);

export interface BadgeProps
  extends
    React.HTMLAttributes<HTMLSpanElement>,
    VariantProps<typeof badgeVariants> {}

export function Badge({ className, variant, ...props }: BadgeProps) {
  return (
    <span className={cn(badgeVariants({ variant }), className)} {...props} />
  );
}
