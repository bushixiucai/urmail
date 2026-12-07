import type { ComponentType, ReactNode } from "react";
import { Link } from "react-router-dom";
import { ArrowUpRight } from "lucide-react";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { cn } from "@/lib/utils";

interface StatCardProps {
  title: string;
  value: ReactNode;
  icon?: ComponentType<{ className?: string }>;
  hint?: ReactNode;
  to?: string;
  className?: string;
}

export function StatCard({
  title,
  value,
  icon: Icon,
  hint,
  to,
  className,
}: StatCardProps) {
  const inner = (
    <Card
      className={cn(
        "bg-[var(--console-surface,var(--card))] border-[var(--console-border,var(--border))] transition-colors",
        to && "hover:border-foreground/30",
        className,
      )}
    >
      <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-1.5">
        <CardTitle className="text-xs font-medium text-muted-foreground">
          {title}
        </CardTitle>
        <div className="flex items-center gap-1 text-muted-foreground">
          {Icon && <Icon className="h-4 w-4" />}
          {to && <ArrowUpRight className="h-3.5 w-3.5" />}
        </div>
      </CardHeader>
      <CardContent>
        <div className="text-2xl font-semibold tracking-tight tabular-nums text-foreground">
          {value}
        </div>
        {hint && (
          <div className="mt-1.5 text-xs text-muted-foreground flex items-center gap-1">
            {hint}
          </div>
        )}
      </CardContent>
    </Card>
  );

  if (to) {
    return (
      <Link to={to} className="block focus-visible:outline-none">
        {inner}
      </Link>
    );
  }
  return inner;
}
