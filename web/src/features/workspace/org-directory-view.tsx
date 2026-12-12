import { useBuiltinAccess } from "./builtin-access";
import { useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Building2,
  CheckSquare,
  FolderTree,
  Mail,
  Search,
  Users,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import {
  vellumCard,
  vellumInput,
  vellumNavItem,
  vellumNavItemActive,
  vellumTag,
} from "@/features/workspace/components/vellum";
import { WorkspacePageHeader } from "@/features/workspace/components/workspace-page-header";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import { WorkspaceUIActions } from "@/features/workspace/ui-actions";
import { cn } from "@/lib/utils";

export interface DirectoryDepartmentNode {
  id: number;
  parent_id?: number | null;
  name: string;
  slug: string;
  sort_order: number;
  member_count?: number;
  children?: DirectoryDepartmentNode[];
}

export interface DirectoryGroup {
  id: number;
  name: string;
  slug: string;
  description?: string;
  alias_email?: string | null;
  member_count?: number;
}

export interface DirectoryMember {
  mailbox_id: number;
  email?: string;
  address?: string;
  display_name?: string;
  title?: string;
  department_id?: number | null;
  department_name?: string;
  group_ids?: number[];
}

interface FlatDepartmentNode extends DirectoryDepartmentNode {
  depth: number;
}

function flattenTree(nodes: DirectoryDepartmentNode[]): FlatDepartmentNode[] {
  // Support both pre-nested `children` trees and flat `parent_id` arrays.
  const hasNestedChildren = nodes.some(
    (n) => Array.isArray(n.children) && n.children.length > 0,
  );
  if (hasNestedChildren) {
    const out: FlatDepartmentNode[] = [];
    const walk = (list: DirectoryDepartmentNode[], depth: number) => {
      const sorted = [...list].sort(
        (a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name),
      );
      for (const item of sorted) {
        out.push({ ...item, depth });
        if (item.children?.length) {
          walk(item.children, depth + 1);
        }
      }
    };
    walk(nodes, 0);
    return out;
  }

  const byParent = new Map<number | null, DirectoryDepartmentNode[]>();
  const ids = new Set(nodes.map((n) => n.id));
  for (const node of nodes) {
    const parentKey =
      node.parent_id && ids.has(node.parent_id) && node.parent_id !== node.id
        ? node.parent_id
        : null;
    const list = byParent.get(parentKey) ?? [];
    list.push(node);
    byParent.set(parentKey, list);
  }
  for (const list of byParent.values()) {
    list.sort(
      (a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name),
    );
  }
  const out: FlatDepartmentNode[] = [];
  const visited = new Set<number>();
  const walk = (parentId: number | null, depth: number) => {
    for (const child of byParent.get(parentId) ?? []) {
      if (visited.has(child.id)) continue;
      visited.add(child.id);
      out.push({ ...child, depth });
      walk(child.id, depth + 1);
    }
  };
  walk(null, 0);
  return out;
}

function initialsFor(name?: string, email?: string): string {
  const source = (name || email || "?").trim();
  const parts = source.split(/\s+/);
  if (parts.length >= 2) {
    return (parts[0].charAt(0) + parts[1].charAt(0)).toUpperCase();
  }
  return source.slice(0, 2).toUpperCase();
}

export function OrgDirectoryView({
  initialMemberId,
  hideHeader = false,
  onClearMemberFilter,
}: {
  initialMemberId?: number;
  hideHeader?: boolean;
  onClearMemberFilter?: () => void;
} = {}) {
  const builtinAccess = useBuiltinAccess();
  const { t } = useTranslation();
  const [selectedDeptId, setSelectedDeptId] = useState<number | null>(null);
  const [selectedGroupId, setSelectedGroupId] = useState<number | null>(null);
  const [searchQuery, setSearchQuery] = useState("");
  const [activeMemberId, setActiveMemberId] = useState<number | undefined>(
    initialMemberId,
  );

  useEffect(() => {
    setActiveMemberId(initialMemberId);
  }, [initialMemberId]);

  const handleClearMemberFilter = () => {
    setActiveMemberId(undefined);
    onClearMemberFilter?.();
  };

  const { data: treeData, isLoading: treeLoading } = useQuery({
    queryKey: ["workspace", "directory", "tree"],
    queryFn: ({ signal }) =>
      mailboxRequest<{ departments?: DirectoryDepartmentNode[] }>(
        "/api/v1/mailbox/directory/tree",
        { signal },
      ),
  });

  const { data: groupsData, isLoading: groupsLoading } = useQuery({
    queryKey: ["workspace", "directory", "groups"],
    queryFn: ({ signal }) =>
      mailboxRequest<{ groups?: DirectoryGroup[] }>(
        "/api/v1/mailbox/directory/groups",
        { signal },
      ),
  });

  const membersUrl = useMemo(() => {
    const qs = new URLSearchParams();
    if (selectedDeptId !== null)
      qs.set("department_id", String(selectedDeptId));
    if (selectedGroupId !== null) qs.set("group_id", String(selectedGroupId));
    if (searchQuery.trim()) qs.set("q", searchQuery.trim());
    const query = qs.toString();
    return query
      ? `/api/v1/mailbox/directory/members?${query}`
      : "/api/v1/mailbox/directory/members";
  }, [selectedDeptId, selectedGroupId, searchQuery]);

  const {
    data: membersData,
    isLoading: membersLoading,
    error: membersError,
  } = useQuery({
    queryKey: [
      "workspace",
      "directory",
      "members",
      selectedDeptId,
      selectedGroupId,
      searchQuery.trim(),
    ],
    queryFn: ({ signal }) =>
      mailboxRequest<{ members?: DirectoryMember[] }>(membersUrl, { signal }),
  });

  const flatDepartments = useMemo(
    () => flattenTree(treeData?.departments ?? []),
    [treeData?.departments],
  );
  const groups = useMemo(() => groupsData?.groups ?? [], [groupsData?.groups]);

  const focusedMember = useMemo(
    () =>
      activeMemberId !== undefined
        ? (membersData?.members ?? []).find(
            (m) => m.mailbox_id === activeMemberId,
          )
        : undefined,
    [membersData?.members, activeMemberId],
  );

  const filteredMembers = useMemo(() => {
    const list = (membersData?.members ?? []).filter(
      (member) => !activeMemberId || member.mailbox_id === activeMemberId,
    );
    const q = searchQuery.trim().toLowerCase();
    return list.filter((member) => {
      if (
        selectedDeptId !== null &&
        member.department_id !== undefined &&
        member.department_id !== selectedDeptId
      ) {
        return false;
      }
      if (
        selectedGroupId !== null &&
        Array.isArray(member.group_ids) &&
        !member.group_ids.includes(selectedGroupId)
      ) {
        return false;
      }
      if (!q) return true;
      const email = (member.email || member.address || "").toLowerCase();
      return (
        (member.display_name ?? "").toLowerCase().includes(q) ||
        email.includes(q) ||
        (member.title ?? "").toLowerCase().includes(q) ||
        (member.department_name ?? "").toLowerCase().includes(q)
      );
    });
  }, [
    membersData?.members,
    searchQuery,
    selectedDeptId,
    selectedGroupId,
    activeMemberId,
  ]);

  const handleSelectDept = (deptId: number | null) => {
    setSelectedDeptId(deptId);
    if (deptId !== null) {
      setSelectedGroupId(null);
    }
  };

  const handleSelectGroup = (groupId: number | null) => {
    setSelectedGroupId((prev) => (prev === groupId ? null : groupId));
    if (groupId !== null) {
      setSelectedDeptId(null);
    }
  };

  const sectionLabel =
    "mb-1.5 flex items-center gap-2 px-2.5 text-[11px] tracking-[0.04em] text-[var(--um-ink-muted)]";
  const countText =
    "ml-2 shrink-0 text-[11px] tabular-nums text-[var(--um-ink-muted)]";
  const secondaryAction =
    "h-8 flex-1 rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3 text-xs font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)] sm:flex-none";
  const searchBox = (
    <div className="relative w-full sm:w-72">
      <Search className="pointer-events-none absolute left-2.5 top-[9px] h-4 w-4 text-[var(--um-ink-muted)]" />
      <Input
        value={searchQuery}
        onChange={(e) => setSearchQuery(e.target.value)}
        placeholder={t("workspace.directory.search_placeholder", {
          defaultValue: "搜索姓名、邮箱、职位或部门...",
        })}
        className={cn(vellumInput, "pl-8")}
      />
    </div>
  );

  return (
    <div
      data-testid="workspace-org-directory"
      className="flex h-full min-h-0 flex-1 flex-col overflow-hidden bg-[var(--um-ground)] lg:flex-row"
    >
      {/* Left panel: Department Tree + Group Filter */}
      <aside className="max-h-60 w-full shrink-0 overflow-y-auto border-b border-[var(--um-border)] bg-[var(--um-ground)] p-3 lg:max-h-none lg:w-64 lg:border-b-0 lg:border-r lg:p-4">
        <div className="space-y-5">
          <div>
            <div className={sectionLabel}>
              <FolderTree className="h-3.5 w-3.5" />
              <span>
                {t("workspace.directory.departments", {
                  defaultValue: "组织部门",
                })}
              </span>
            </div>
            <div className="space-y-0.5">
              <button
                type="button"
                data-testid="directory-dept-all"
                onClick={() => handleSelectDept(null)}
                className={cn(
                  vellumNavItem,
                  selectedDeptId === null &&
                    selectedGroupId === null &&
                    vellumNavItemActive,
                )}
              >
                <span>
                  {t("workspace.directory.all_members", {
                    defaultValue: "全部同事",
                  })}
                </span>
              </button>
              {treeLoading ? (
                <p className="px-2.5 py-2 text-xs text-[var(--um-ink-muted)]">
                  {t("common.loading", { defaultValue: "加载中..." })}
                </p>
              ) : (
                flatDepartments.map((dept) => (
                  <button
                    key={dept.id}
                    type="button"
                    data-testid={`directory-dept-${dept.id}`}
                    onClick={() => handleSelectDept(dept.id)}
                    style={{ paddingLeft: `${10 + dept.depth * 14}px` }}
                    className={cn(
                      vellumNavItem,
                      "relative pl-0",
                      selectedDeptId === dept.id && vellumNavItemActive,
                    )}
                  >
                    {Array.from({ length: dept.depth }, (_, level) => (
                      <span
                        key={level}
                        aria-hidden="true"
                        className="absolute inset-y-0 w-px bg-[var(--um-border)]"
                        style={{ left: `${14 + level * 14}px` }}
                      />
                    ))}
                    <span className="truncate">{dept.name}</span>
                    {typeof dept.member_count === "number" && (
                      <span className={countText}>{dept.member_count}</span>
                    )}
                  </button>
                ))
              )}
            </div>
          </div>

          <div>
            <div className={sectionLabel}>
              <Users className="h-3.5 w-3.5" />
              <span>
                {t("workspace.directory.groups", { defaultValue: "协作群组" })}
              </span>
            </div>
            {groupsLoading ? (
              <p className="px-2.5 py-2 text-xs text-[var(--um-ink-muted)]">
                {t("common.loading", { defaultValue: "加载中..." })}
              </p>
            ) : groups.length === 0 ? (
              <p className="px-2.5 py-1 text-xs text-[var(--um-ink-muted)]">
                {t("workspace.directory.no_groups", {
                  defaultValue: "暂无群组",
                })}
              </p>
            ) : (
              <div className="space-y-0.5">
                {groups.map((group) => (
                  <button
                    key={group.id}
                    type="button"
                    data-testid={`directory-group-${group.id}`}
                    onClick={() => handleSelectGroup(group.id)}
                    className={cn(
                      vellumNavItem,
                      selectedGroupId === group.id && vellumNavItemActive,
                    )}
                  >
                    <span className="truncate">{group.name}</span>
                    {typeof group.member_count === "number" && (
                      <span className={countText}>{group.member_count}</span>
                    )}
                  </button>
                ))}
              </div>
            )}
          </div>
        </div>
      </aside>

      {/* Right panel: Search + member list */}
      <div className="flex min-w-0 flex-1 flex-col overflow-hidden">
        {hideHeader ? (
          <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b border-[var(--um-border)] px-4 py-3 md:px-6">
            {searchBox}
          </div>
        ) : (
          <WorkspacePageHeader
            title={t("workspace.directory.title", {
              defaultValue: "组织通讯录",
            })}
            subtitle={t("workspace.directory.subtitle", {
              defaultValue: "按部门或群组查找同事，快速发信或指派任务。",
            })}
            actions={searchBox}
          />
        )}

        <div className="flex-1 overflow-y-auto p-4 md:p-6">
          {activeMemberId !== undefined && (
            <div
              data-testid="directory-member-filter-chip"
              className="mb-4 flex flex-wrap items-center gap-2"
            >
              <span className="inline-flex items-center gap-1.5 rounded-full border border-[var(--um-border)] bg-[var(--um-surface)] py-1 pl-2.5 pr-1.5 text-xs font-medium text-[var(--um-ink)]">
                <span>
                  {focusedMember?.display_name ||
                    focusedMember?.email ||
                    focusedMember?.address ||
                    `#${activeMemberId}`}
                </span>
                <button
                  type="button"
                  data-testid="directory-member-filter-clear"
                  onClick={handleClearMemberFilter}
                  aria-label={t("action.clear")}
                  title={t("action.clear")}
                  className="inline-flex h-4 w-4 items-center justify-center rounded-full text-[var(--um-ink-muted)] transition-colors hover:bg-[var(--um-row-hover)] hover:text-[var(--um-ink)]"
                >
                  <X className="h-3 w-3" />
                </button>
              </span>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={handleClearMemberFilter}
                className="h-7 rounded-lg px-2 text-xs text-[var(--um-ink-secondary)] hover:text-[var(--um-ink)]"
              >
                {t("workspace.directory.all_members", {
                  defaultValue: "全部同事",
                })}
              </Button>
            </div>
          )}
          {focusedMember && (
            <div className="mb-4 empty:hidden">
              <WorkspaceUIActions
                point="directory.person.card"
                display="panel"
                context={{
                  email: (
                    focusedMember.email ||
                    focusedMember.address ||
                    ""
                  ).trim(),
                  display_name: focusedMember.display_name ?? "",
                }}
              />
            </div>
          )}
          {membersError ? (
            <EmptyState
              icon={<Building2 className="h-6 w-6" />}
              className={directoryEmptyState}
              title={t("workspace.directory.load_error", {
                defaultValue: "无法加载通讯录",
              })}
              description={
                membersError instanceof Error ? membersError.message : undefined
              }
            />
          ) : membersLoading ? (
            <div className="py-12 text-center text-sm text-[var(--um-ink-muted)]">
              {t("common.loading", { defaultValue: "加载中..." })}
            </div>
          ) : filteredMembers.length === 0 ? (
            <EmptyState
              icon={<Users className="h-6 w-6" />}
              className={directoryEmptyState}
              title={t("workspace.directory.empty_title", {
                defaultValue: "未找到匹配的同事",
              })}
              description={t("workspace.directory.empty_desc", {
                defaultValue: "尝试切换部门、群组或清空搜索关键词。",
              })}
            />
          ) : (
            <ul className={cn(vellumCard, "overflow-hidden")}>
              {filteredMembers.map((member) => {
                const email = (member.email || member.address || "").trim();
                const displayName = member.display_name || email;
                const composeHref = `/workspace/mail/compose?to=${encodeURIComponent(email)}`;
                const taskHref = `/workspace/tasks?new=1&assignee=${encodeURIComponent(email)}`;
                return (
                  <li
                    key={member.mailbox_id || email}
                    data-testid={`colleague-card-${member.mailbox_id}`}
                    className="flex flex-col gap-3 border-b border-[var(--um-border)] px-4 py-3 transition-colors last:border-b-0 hover:bg-[var(--um-row-hover)] sm:flex-row sm:items-center"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-3">
                      <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-[var(--um-ink)] text-xs font-semibold text-[var(--um-ground)]">
                        {initialsFor(member.display_name, email)}
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-[13.5px] font-semibold text-[var(--um-ink)]">
                          {displayName}
                        </div>
                        <div className="truncate text-xs text-[var(--um-ink-muted)]">
                          {email}
                        </div>
                        {(member.title || member.department_name) && (
                          <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                            {member.title && (
                              <span className={vellumTag}>{member.title}</span>
                            )}
                            {member.department_name && (
                              <span className={vellumTag}>
                                {member.department_name}
                              </span>
                            )}
                          </div>
                        )}
                      </div>
                    </div>

                    <div className="flex items-center gap-2 sm:shrink-0">
                      <Button
                        asChild
                        variant="outline"
                        size="sm"
                        className={secondaryAction}
                      >
                        <Link to={composeHref}>
                          <Mail className="mr-1.5 h-3.5 w-3.5" />
                          {t("workspace.directory.send_mail", {
                            defaultValue: "发邮件",
                          })}
                        </Link>
                      </Button>
                      {builtinAccess.tasks && (
                        <Button
                          asChild
                          variant="outline"
                          size="sm"
                          className={secondaryAction}
                        >
                          <Link to={taskHref}>
                            <CheckSquare className="mr-1.5 h-3.5 w-3.5" />
                            {t("workspace.directory.assign_task", {
                              defaultValue: "派任务",
                            })}
                          </Link>
                        </Button>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </div>
    </div>
  );
}

const directoryEmptyState =
  "rounded-xl border-solid border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]";
