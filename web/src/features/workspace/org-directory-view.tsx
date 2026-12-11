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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { WorkspacePageHeader } from "@/features/workspace/components/workspace-page-header";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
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

  return (
    <div
      data-testid="workspace-org-directory"
      className="flex h-full min-h-0 flex-1 flex-col overflow-hidden bg-background lg:flex-row"
    >
      {/* Left panel: Department Tree + Group Filter */}
      <aside className="max-h-60 w-full shrink-0 border-b border-border bg-muted/20 p-4 overflow-y-auto lg:max-h-none lg:w-72 lg:border-b-0 lg:border-r">
        <div className="space-y-5">
          <div>
            <div className="mb-2 flex items-center gap-2 text-xs font-semibold text-muted-foreground">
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
                  "flex w-full items-center justify-between rounded-md px-2.5 py-1.5 text-sm transition-colors",
                  selectedDeptId === null && selectedGroupId === null
                    ? "bg-primary/10 font-medium text-primary"
                    : "text-foreground hover:bg-muted",
                )}
              >
                <span>
                  {t("workspace.directory.all_members", {
                    defaultValue: "全部同事",
                  })}
                </span>
              </button>
              {treeLoading ? (
                <p className="px-2.5 py-2 text-xs text-muted-foreground">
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
                      "flex w-full items-center justify-between rounded-md pr-2.5 py-1.5 text-sm transition-colors",
                      selectedDeptId === dept.id
                        ? "bg-primary/10 font-medium text-primary"
                        : "text-foreground hover:bg-muted",
                    )}
                  >
                    <span className="truncate">{dept.name}</span>
                    {typeof dept.member_count === "number" && (
                      <Badge
                        variant="secondary"
                        className="ml-2 text-[10px] tabular-nums"
                      >
                        {dept.member_count}
                      </Badge>
                    )}
                  </button>
                ))
              )}
            </div>
          </div>

          <div>
            <div className="mb-2 flex items-center gap-2 text-xs font-semibold text-muted-foreground">
              <Users className="h-3.5 w-3.5" />
              <span>
                {t("workspace.directory.groups", { defaultValue: "协作群组" })}
              </span>
            </div>
            {groupsLoading ? (
              <p className="px-2.5 py-2 text-xs text-muted-foreground">
                {t("common.loading", { defaultValue: "加载中..." })}
              </p>
            ) : groups.length === 0 ? (
              <p className="px-2.5 py-1 text-xs text-muted-foreground">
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
                      "flex w-full items-center justify-between rounded-md px-2.5 py-1.5 text-sm transition-colors",
                      selectedGroupId === group.id
                        ? "bg-primary/10 font-medium text-primary"
                        : "text-foreground hover:bg-muted",
                    )}
                  >
                    <span className="truncate">{group.name}</span>
                    {typeof group.member_count === "number" && (
                      <Badge
                        variant="secondary"
                        className="ml-2 text-[10px] tabular-nums"
                      >
                        {group.member_count}
                      </Badge>
                    )}
                  </button>
                ))}
              </div>
            )}
          </div>
        </div>
      </aside>

      {/* Right panel: Search + Colleague Cards */}
      <div className="flex min-w-0 flex-1 flex-col overflow-hidden">
        {hideHeader ? (
          <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border/60 px-4 py-3 md:px-6 shrink-0">
            <div className="relative w-full sm:w-72">
              <Search className="pointer-events-none absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
              <Input
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={t("workspace.directory.search_placeholder", {
                  defaultValue: "搜索姓名、邮箱、职位或部门...",
                })}
                className="pl-8"
              />
            </div>
          </div>
        ) : (
          <WorkspacePageHeader
            title={t("workspace.directory.title", {
              defaultValue: "组织通讯录",
            })}
            subtitle={t("workspace.directory.subtitle", {
              defaultValue: "按部门或群组查找同事，快速发信或指派任务。",
            })}
            actions={
              <div className="relative w-full sm:w-72">
                <Search className="pointer-events-none absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
                <Input
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  placeholder={t("workspace.directory.search_placeholder", {
                    defaultValue: "搜索姓名、邮箱、职位或部门...",
                  })}
                  className="pl-8"
                />
              </div>
            }
          />
        )}

        <div className="flex-1 overflow-y-auto p-6">
          {activeMemberId !== undefined && (
            <div
              data-testid="directory-member-filter-chip"
              className="mb-4 flex flex-wrap items-center gap-2"
            >
              <Badge
                variant="secondary"
                className="gap-1.5 py-1 pl-2.5 pr-1.5 text-xs"
              >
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
                  className="inline-flex h-4 w-4 items-center justify-center rounded-full hover:bg-muted-foreground/20 transition-colors"
                >
                  <X className="h-3 w-3" />
                </button>
              </Badge>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={handleClearMemberFilter}
                className="h-7 px-2 text-xs text-muted-foreground hover:text-foreground"
              >
                {t("workspace.directory.all_members", {
                  defaultValue: "全部同事",
                })}
              </Button>
            </div>
          )}
          {membersError ? (
            <EmptyState
              icon={<Building2 className="h-6 w-6" />}
              title={t("workspace.directory.load_error", {
                defaultValue: "无法加载通讯录",
              })}
              description={
                membersError instanceof Error ? membersError.message : undefined
              }
            />
          ) : membersLoading ? (
            <div className="py-12 text-center text-sm text-muted-foreground">
              {t("common.loading", { defaultValue: "加载中..." })}
            </div>
          ) : filteredMembers.length === 0 ? (
            <EmptyState
              icon={<Users className="h-6 w-6" />}
              title={t("workspace.directory.empty_title", {
                defaultValue: "未找到匹配的同事",
              })}
              description={t("workspace.directory.empty_desc", {
                defaultValue: "尝试切换部门、群组或清空搜索关键词。",
              })}
            />
          ) : (
            <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
              {filteredMembers.map((member) => {
                const email = (member.email || member.address || "").trim();
                const displayName = member.display_name || email;
                const composeHref = `/workspace/mail/compose?to=${encodeURIComponent(email)}`;
                const taskHref = `/workspace/tasks?new=1&assignee=${encodeURIComponent(email)}`;
                return (
                  <Card
                    key={member.mailbox_id || email}
                    data-testid={`colleague-card-${member.mailbox_id}`}
                    className="border-border"
                  >
                    <CardContent className="p-4 space-y-3">
                      <div className="flex items-start gap-3">
                        <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-primary/10 text-sm font-semibold text-primary">
                          {initialsFor(member.display_name, email)}
                        </div>
                        <div className="min-w-0 flex-1">
                          <div className="truncate font-medium text-sm text-foreground">
                            {displayName}
                          </div>
                          <div className="truncate text-xs text-muted-foreground">
                            {email}
                          </div>
                          <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                            {member.title && (
                              <Badge
                                variant="secondary"
                                className="text-[11px]"
                              >
                                {member.title}
                              </Badge>
                            )}
                            {member.department_name && (
                              <Badge variant="outline" className="text-[11px]">
                                {member.department_name}
                              </Badge>
                            )}
                          </div>
                        </div>
                      </div>

                      <div className="flex items-center gap-2 pt-1">
                        <Button
                          asChild
                          variant="outline"
                          size="sm"
                          className="flex-1"
                        >
                          <Link to={composeHref}>
                            <Mail className="h-3.5 w-3.5 mr-1.5" />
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
                            className="flex-1"
                          >
                            <Link to={taskHref}>
                              <CheckSquare className="h-3.5 w-3.5 mr-1.5" />
                              {t("workspace.directory.assign_task", {
                                defaultValue: "派任务",
                              })}
                            </Link>
                          </Button>
                        )}
                      </div>
                    </CardContent>
                  </Card>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
