import { type ReactNode } from "react";
import {
  type ColumnDef,
  type RowSelectionState,
  flexRender,
  getCoreRowModel,
  useReactTable,
} from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import { ChevronLeft, ChevronRight, Inbox } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { EmptyState } from "@/components/ui/empty-state";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { cn } from "@/lib/utils";

export interface DataTablePagination {
  page: number;
  pageSize: number;
  total: number;
  onPageChange: (page: number) => void;
}

interface DataTableProps<TData> {
  columns: ColumnDef<TData, unknown>[];
  data: TData[];
  getRowId?: (row: TData) => string;
  loading?: boolean;
  skeletonRows?: number;
  emptyIcon?: ReactNode;
  emptyTitle?: string;
  emptyDescription?: string;
  emptyAction?: ReactNode;
  pagination?: DataTablePagination;
  enableRowSelection?: boolean;
  rowSelection?: RowSelectionState;
  onRowSelectionChange?: (next: RowSelectionState) => void;
  bulkActions?: (selectedRows: TData[], clear: () => void) => ReactNode;
  onRowClick?: (row: TData) => void;
  className?: string;
}

export function DataTable<TData>({
  columns,
  data,
  getRowId,
  loading = false,
  skeletonRows = 5,
  emptyIcon,
  emptyTitle,
  emptyDescription,
  emptyAction,
  pagination,
  enableRowSelection = false,
  rowSelection = {},
  onRowSelectionChange,
  bulkActions,
  onRowClick,
  className,
}: DataTableProps<TData>) {
  const { t } = useTranslation();

  const selectionColumn: ColumnDef<TData, unknown> = {
    id: "__select__",
    header: ({ table }) => (
      <Checkbox
        aria-label={t("console.table.select_all", { defaultValue: "全选" })}
        checked={
          table.getIsAllPageRowsSelected()
            ? true
            : table.getIsSomePageRowsSelected()
              ? "indeterminate"
              : false
        }
        onCheckedChange={(checked) =>
          table.toggleAllPageRowsSelected(checked === true)
        }
      />
    ),
    cell: ({ row }) => (
      <div onClick={(e) => e.stopPropagation()}>
        <Checkbox
          aria-label={t("console.table.select_row", { defaultValue: "选择行" })}
          checked={row.getIsSelected()}
          onCheckedChange={(checked) => row.toggleSelected(checked === true)}
        />
      </div>
    ),
    size: 40,
  };

  const mergedColumns = enableRowSelection
    ? [selectionColumn, ...columns]
    : columns;

  const table = useReactTable({
    data,
    columns: mergedColumns,
    getRowId,
    enableRowSelection,
    state: {
      rowSelection,
    },
    onRowSelectionChange: (updater) => {
      if (!onRowSelectionChange) return;
      const next =
        typeof updater === "function" ? updater(rowSelection) : updater;
      onRowSelectionChange(next);
    },
    getCoreRowModel: getCoreRowModel(),
    manualPagination: true,
  });

  const selectedRows = table
    .getSelectedRowModel()
    .rows.map((row) => row.original);

  const totalPages = pagination
    ? Math.max(
        1,
        Math.ceil(pagination.total / Math.max(1, pagination.pageSize)),
      )
    : 1;

  return (
    <div className={cn("space-y-3", className)}>
      {enableRowSelection && selectedRows.length > 0 && bulkActions && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/60 px-3.5 py-2 text-sm">
          <span className="font-medium text-foreground tabular-nums">
            {t("console.table.selected_count", {
              count: selectedRows.length,
              defaultValue: `已选 ${selectedRows.length} 项`,
            })}
          </span>
          <div className="flex flex-wrap items-center gap-2">
            {bulkActions(selectedRows, () => onRowSelectionChange?.({}))}
          </div>
        </div>
      )}

      <div className="rounded-lg border border-border bg-card overflow-hidden">
        <Table>
          <TableHeader className="bg-muted/40">
            {table.getHeaderGroups().map((headerGroup) => (
              <TableRow key={headerGroup.id} className="hover:bg-transparent">
                {headerGroup.headers.map((header) => (
                  <TableHead key={header.id}>
                    {header.isPlaceholder
                      ? null
                      : flexRender(
                          header.column.columnDef.header,
                          header.getContext(),
                        )}
                  </TableHead>
                ))}
              </TableRow>
            ))}
          </TableHeader>
          <TableBody>
            {loading ? (
              Array.from({ length: skeletonRows }).map((_, idx) => (
                <TableRow
                  key={`skeleton-${idx}`}
                  className="hover:bg-transparent"
                >
                  {mergedColumns.map((_, colIdx) => (
                    <TableCell key={`skeleton-cell-${colIdx}`}>
                      <Skeleton className="h-4 w-full max-w-[180px]" />
                    </TableCell>
                  ))}
                </TableRow>
              ))
            ) : table.getRowModel().rows.length === 0 ? (
              <TableRow className="hover:bg-transparent">
                <TableCell colSpan={mergedColumns.length} className="p-0">
                  <EmptyState
                    icon={emptyIcon ?? <Inbox className="h-5 w-5" />}
                    title={
                      emptyTitle ??
                      t("console.table.empty", { defaultValue: "暂无数据" })
                    }
                    description={emptyDescription}
                    action={emptyAction}
                  />
                </TableCell>
              </TableRow>
            ) : (
              table.getRowModel().rows.map((row) => (
                <TableRow
                  key={row.id}
                  data-state={row.getIsSelected() ? "selected" : undefined}
                  className={cn(onRowClick && "cursor-pointer")}
                  onClick={
                    onRowClick ? () => onRowClick(row.original) : undefined
                  }
                >
                  {row.getVisibleCells().map((cell) => (
                    <TableCell key={cell.id}>
                      {flexRender(
                        cell.column.columnDef.cell,
                        cell.getContext(),
                      )}
                    </TableCell>
                  ))}
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </div>

      {pagination && pagination.total > pagination.pageSize && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className="tabular-nums">
            {t("console.table.pagination_summary", {
              page: pagination.page,
              totalPages,
              total: pagination.total,
              defaultValue: `第 ${pagination.page} / ${totalPages} 页 · 共 ${pagination.total} 条`,
            })}
          </span>
          <div className="flex items-center gap-1.5">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={loading || pagination.page <= 1}
              onClick={() => pagination.onPageChange(pagination.page - 1)}
            >
              <ChevronLeft className="h-3.5 w-3.5 mr-1" />
              {t("pagination.prev", { defaultValue: "上一页" })}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={loading || pagination.page >= totalPages}
              onClick={() => pagination.onPageChange(pagination.page + 1)}
            >
              {t("pagination.next", { defaultValue: "下一页" })}
              <ChevronRight className="h-3.5 w-3.5 ml-1" />
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
