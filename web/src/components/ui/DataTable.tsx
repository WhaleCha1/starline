import { useState, type ReactNode } from 'react';
import {
  flexRender,
  getCoreRowModel,
  getSortedRowModel,
  useReactTable,
  type ColumnDef,
  type SortingState,
} from '@tanstack/react-table';
import { ArrowDown, ArrowUp, ArrowUpDown } from 'lucide-react';
import { cn } from '../../lib/format';

export interface DataTableProps<TData> {
  data: TData[];
  columns: ColumnDef<TData, unknown>[];
  initialSorting?: SortingState;
  loading?: boolean;
  skeletonRows?: number;
  error?: string | null;
  onRetry?: () => void;
  emptyTitle?: string;
  emptyHint?: string;
  emptyAction?: ReactNode;
  selectedRowId?: string;
  getRowId?: (row: TData, index: number) => string;
  onRowClick?: (row: TData) => void;
  rowClassName?: (row: TData) => string | undefined;
  stickyHeader?: boolean;
  maxHeightClass?: string;
  className?: string;
}

export function DataTable<TData>({
  data,
  columns,
  initialSorting = [],
  loading = false,
  skeletonRows = 5,
  error = null,
  onRetry,
  emptyTitle = '暂无数据',
  emptyHint,
  emptyAction,
  selectedRowId,
  getRowId,
  onRowClick,
  rowClassName,
  stickyHeader = true,
  maxHeightClass,
  className,
}: DataTableProps<TData>) {
  const [sorting, setSorting] = useState<SortingState>(initialSorting);

  const table = useReactTable({
    data,
    columns,
    state: { sorting },
    onSortingChange: setSorting,
    getCoreRowModel: getCoreRowModel(),
    getSortedRowModel: getSortedRowModel(),
    getRowId,
  });

  if (error) {
    return (
      <div
        className={cn(
          'flex flex-col items-center justify-center gap-2 rounded-lg border border-err-border bg-err-soft/60 px-4 py-10 text-center',
          className,
        )}
      >
        <div className="inline-flex items-center gap-1.5 text-sm font-medium text-err">
          <span className="fail-cross text-err" aria-hidden="true" />
          <span>加载失败</span>
        </div>
        <p className="max-w-[460px] text-xs text-text-2">{error}</p>
        {onRetry && (
          <button
            type="button"
            onClick={onRetry}
            className="mt-1 inline-flex h-7 items-center rounded-md border border-err-border bg-raised px-3 text-xs font-medium text-text hover:bg-hover cursor-pointer"
          >
            重试
          </button>
        )}
      </div>
    );
  }

  if (loading && data.length === 0) {
    return (
      <div
        className={cn(
          'rounded-lg border border-line-subtle bg-sunken p-3 space-y-2',
          className,
        )}
      >
        {Array.from({ length: skeletonRows }).map((_, idx) => (
          <div
            key={idx}
            className="h-[var(--density-row-h)] rounded-sm bg-overlay animate-pulse"
          />
        ))}
      </div>
    );
  }

  if (data.length === 0) {
    return (
      <div
        className={cn(
          'flex flex-col items-center justify-center gap-1.5 rounded-lg border border-line-subtle bg-sunken px-4 py-10 text-center',
          className,
        )}
      >
        <div className="text-sm font-medium text-text-2">{emptyTitle}</div>
        {emptyHint && <p className="text-xs text-text-3">{emptyHint}</p>}
        {emptyAction && <div className="mt-2">{emptyAction}</div>}
      </div>
    );
  }

  return (
    <div
      className={cn(
        'overflow-auto rounded-lg border border-line-subtle bg-sunken',
        maxHeightClass,
        className,
      )}
    >
      <table className="w-full text-left text-xs border-collapse">
        <thead className={cn(stickyHeader && 'sticky top-0 z-10 bg-raised')}>
          {table.getHeaderGroups().map((hg) => (
            <tr
              key={hg.id}
              className="border-b border-line-subtle text-micro text-text-3 cjk-label"
            >
              {hg.headers.map((header) => {
                const canSort = header.column.getCanSort();
                const sortDir = header.column.getIsSorted();
                const meta = header.column.columnDef.meta as
                  | { align?: 'left' | 'right' | 'center'; className?: string }
                  | undefined;
                const align = meta?.align ?? 'left';
                return (
                  <th
                    key={header.id}
                    scope="col"
                    className={cn(
                      'px-3 py-2 font-medium whitespace-nowrap',
                      align === 'right' && 'text-right',
                      align === 'center' && 'text-center',
                      meta?.className,
                    )}
                  >
                    {header.isPlaceholder ? null : canSort ? (
                      <button
                        type="button"
                        onClick={header.column.getToggleSortingHandler()}
                        className={cn(
                          'inline-flex items-center gap-1 hover:text-text cursor-pointer',
                          align === 'right' && 'flex-row-reverse',
                        )}
                      >
                        <span>
                          {flexRender(header.column.columnDef.header, header.getContext())}
                        </span>
                        {sortDir === 'asc' ? (
                          <ArrowUp className="h-3 w-3 text-accent shrink-0" />
                        ) : sortDir === 'desc' ? (
                          <ArrowDown className="h-3 w-3 text-accent shrink-0" />
                        ) : (
                          <ArrowUpDown className="h-3 w-3 opacity-40 shrink-0" />
                        )}
                      </button>
                    ) : (
                      flexRender(header.column.columnDef.header, header.getContext())
                    )}
                  </th>
                );
              })}
            </tr>
          ))}
        </thead>
        <tbody className="divide-y divide-line-subtle">
          {table.getRowModel().rows.map((row) => {
            const isSelected = selectedRowId !== undefined && row.id === selectedRowId;
            return (
              <tr
                key={row.id}
                onClick={onRowClick ? () => onRowClick(row.original) : undefined}
                aria-selected={onRowClick ? isSelected : undefined}
                className={cn(
                  'h-[var(--density-row-h)] transition-colors',
                  onRowClick && 'cursor-pointer',
                  isSelected
                    ? 'bg-selected/75 hover:bg-selected'
                    : 'hover:bg-hover/70',
                  rowClassName?.(row.original),
                )}
              >
                {row.getVisibleCells().map((cell) => {
                  const meta = cell.column.columnDef.meta as
                    | { align?: 'left' | 'right' | 'center'; cellClassName?: string }
                    | undefined;
                  const align = meta?.align ?? 'left';
                  return (
                    <td
                      key={cell.id}
                      className={cn(
                        'px-3 py-1.5',
                        align === 'right' && 'text-right',
                        align === 'center' && 'text-center',
                        meta?.cellClassName,
                      )}
                    >
                      {flexRender(cell.column.columnDef.cell, cell.getContext())}
                    </td>
                  );
                })}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
