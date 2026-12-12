import { useEffect, useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Building2,
  Eye,
  FolderTree,
  Pencil,
  Plus,
  Trash2,
  UserMinus,
  UserPlus,
  Users,
} from "lucide-react";
import { useAuth } from "@/app/auth-context";
import {
  ConsoleTabs,
  type ConsoleTabItem,
  ForbiddenState,
  InlineAlert,
  PageHeader,
} from "@/components/console";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import { request } from "@/lib/api/client";
import { useApiErrorMessage } from "@/lib/api/use-api-error-message";
import { cn } from "@/lib/utils";

export interface OrgDepartment {
  id: number;
  parent_id?: number | null;
  name: string;
  slug: string;
  sort_order: number;
  manager_mailbox_id?: number | null;
  manager_email?: string | null;
  member_count?: number;
}

export interface DepartmentMember {
  department_id: number;
  mailbox_id: number;
  email: string;
  display_name?: string;
  is_primary?: boolean;
  title?: string;
}

export interface OrgGroup {
  id: number;
  name: string;
  slug: string;
  description?: string;
  alias_email?: string | null;
  sync_alias: boolean;
  member_count?: number;
}

export interface GroupMember {
  group_id: number;
  mailbox_id: number;
  email: string;
  display_name?: string;
  role: "member" | "owner";
}

export interface MailboxOption {
  id: number;
  email: string;
  display_name?: string;
}

export type DirectoryVisibilityPolicy = "all" | "domain" | "department";

type OrgTab = "departments" | "groups" | "visibility";

interface DepartmentNode extends OrgDepartment {
  depth: number;
}

const CONSOLE_CARD_CLASS =
  "border-[var(--console-border,var(--border))] bg-[var(--console-surface,var(--card))] shadow-[var(--console-shadow-card,none)]";

function slugify(value: string): string {
  return value
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
}

function flattenDepartmentTree(departments: OrgDepartment[]): DepartmentNode[] {
  const byParent = new Map<number | null, OrgDepartment[]>();
  const ids = new Set(departments.map((d) => d.id));
  for (const dept of departments) {
    const parentKey =
      dept.parent_id && ids.has(dept.parent_id) && dept.parent_id !== dept.id
        ? dept.parent_id
        : null;
    const list = byParent.get(parentKey) ?? [];
    list.push(dept);
    byParent.set(parentKey, list);
  }
  for (const list of byParent.values()) {
    list.sort(
      (a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name),
    );
  }

  const result: DepartmentNode[] = [];
  const visited = new Set<number>();
  const walk = (parentId: number | null, depth: number) => {
    const children = byParent.get(parentId) ?? [];
    for (const child of children) {
      if (visited.has(child.id)) continue;
      visited.add(child.id);
      result.push({ ...child, depth });
      walk(child.id, depth + 1);
    }
  };
  walk(null, 0);
  return result;
}

export function OrganizationPage() {
  const { t } = useTranslation();
  const { hasPermission } = useAuth();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();
  const errorMessage = useApiErrorMessage();

  const canRead =
    hasPermission("mailboxes:read") || hasPermission("mailboxes:write");
  const canWrite = hasPermission("mailboxes:write");

  const rawTab = searchParams.get("tab");
  const activeTab: OrgTab =
    rawTab === "groups" || rawTab === "visibility" ? rawTab : "departments";

  const setActiveTab = (next: OrgTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "departments") {
      params.delete("tab");
    } else {
      params.set("tab", next);
    }
    setSearchParams(params, { replace: true });
  };

  // --- Shared Mailboxes list for manager & member selection ---
  const { data: mailboxesData } = useQuery({
    queryKey: ["console", "org", "mailboxes"],
    enabled: canRead,
    queryFn: ({ signal }) =>
      request<{ mailboxes?: MailboxOption[]; items?: MailboxOption[] }>(
        "/api/v1/mailboxes?page_size=200",
        { signal },
      ),
  });
  const mailboxes = useMemo(
    () => mailboxesData?.mailboxes ?? mailboxesData?.items ?? [],
    [mailboxesData],
  );

  // --- Departments ---
  const {
    data: departmentsData,
    isLoading: departmentsLoading,
    error: departmentsError,
  } = useQuery({
    queryKey: ["console", "org", "departments"],
    enabled: canRead,
    queryFn: ({ signal }) =>
      request<{ departments?: OrgDepartment[] }>("/api/v1/org/departments", {
        signal,
      }),
  });
  const departments = useMemo(
    () => departmentsData?.departments ?? [],
    [departmentsData],
  );
  const departmentNodes = useMemo(
    () => flattenDepartmentTree(departments),
    [departments],
  );

  const [selectedDeptId, setSelectedDeptId] = useState<number | null>(null);
  const selectedDept = useMemo(
    () => departments.find((d) => d.id === selectedDeptId) ?? null,
    [departments, selectedDeptId],
  );

  const { data: deptMembersData, isLoading: deptMembersLoading } = useQuery({
    queryKey: ["console", "org", "department-members", selectedDeptId],
    enabled: canRead && selectedDeptId !== null,
    queryFn: ({ signal }) =>
      request<{ members?: DepartmentMember[] }>(
        `/api/v1/org/departments/${selectedDeptId}/members`,
        { signal },
      ),
  });
  const deptMembers = deptMembersData?.members ?? [];

  // Department editor dialog state
  const [deptDialogOpen, setDeptDialogOpen] = useState(false);
  const [editingDept, setEditingDept] = useState<OrgDepartment | null>(null);
  const [deptName, setDeptName] = useState("");
  const [deptSlug, setDeptSlug] = useState("");
  const [deptSlugTouched, setDeptSlugTouched] = useState(false);
  const [deptParentId, setDeptParentId] = useState<string>("none");
  const [deptSortOrder, setDeptSortOrder] = useState("0");
  const [deptManagerId, setDeptManagerId] = useState<string>("none");
  const [deptDeleteTarget, setDeptDeleteTarget] =
    useState<OrgDepartment | null>(null);

  // Add / remove department member state
  const [deptMemberMailboxId, setDeptMemberMailboxId] = useState<string>("");
  const [deptMemberTitle, setDeptMemberTitle] = useState("");
  const [deptMemberPrimary, setDeptMemberPrimary] = useState(true);
  const [deptMemberRemoveTarget, setDeptMemberRemoveTarget] =
    useState<DepartmentMember | null>(null);

  const openCreateDept = (parentId?: number | null) => {
    setEditingDept(null);
    setDeptName("");
    setDeptSlug("");
    setDeptSlugTouched(false);
    setDeptParentId(parentId ? String(parentId) : "none");
    setDeptSortOrder("0");
    setDeptManagerId("none");
    setDeptDialogOpen(true);
  };

  const openEditDept = (dept: OrgDepartment) => {
    setEditingDept(dept);
    setDeptName(dept.name);
    setDeptSlug(dept.slug);
    setDeptSlugTouched(true);
    setDeptParentId(dept.parent_id ? String(dept.parent_id) : "none");
    setDeptSortOrder(String(dept.sort_order ?? 0));
    setDeptManagerId(
      dept.manager_mailbox_id ? String(dept.manager_mailbox_id) : "none",
    );
    setDeptDialogOpen(true);
  };

  const saveDeptMutation = useMutation({
    mutationFn: async () => {
      const payload = {
        name: deptName.trim(),
        slug: (deptSlug.trim() || slugify(deptName)).toLowerCase(),
        parent_id: deptParentId === "none" ? null : Number(deptParentId),
        sort_order: Number(deptSortOrder) || 0,
        manager_mailbox_id:
          deptManagerId === "none" ? null : Number(deptManagerId),
      };
      if (editingDept) {
        return request(`/api/v1/org/departments/${editingDept.id}`, {
          method: "PUT",
          body: payload,
        });
      }
      return request("/api/v1/org/departments", {
        method: "POST",
        body: payload,
      });
    },
    onSuccess: () => {
      toast.success(
        editingDept
          ? t("org.departments.updated", { defaultValue: "部门已更新" })
          : t("org.departments.created", { defaultValue: "部门已创建" }),
      );
      setDeptDialogOpen(false);
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "departments"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const deleteDeptMutation = useMutation({
    mutationFn: (id: number) =>
      request(`/api/v1/org/departments/${id}`, { method: "DELETE" }),
    onSuccess: (_data, id) => {
      toast.success(
        t("org.departments.deleted", { defaultValue: "部门已删除" }),
      );
      if (selectedDeptId === id) setSelectedDeptId(null);
      setDeptDeleteTarget(null);
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "departments"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const addDeptMemberMutation = useMutation({
    mutationFn: () =>
      request(`/api/v1/org/departments/${selectedDeptId}/members`, {
        method: "POST",
        body: {
          mailbox_id: Number(deptMemberMailboxId),
          title: deptMemberTitle.trim(),
          is_primary: deptMemberPrimary,
        },
      }),
    onSuccess: () => {
      toast.success(
        t("org.departments.member_added", { defaultValue: "已添加部门成员" }),
      );
      setDeptMemberMailboxId("");
      setDeptMemberTitle("");
      setDeptMemberPrimary(true);
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "department-members", selectedDeptId],
      });
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "departments"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const removeDeptMemberMutation = useMutation({
    mutationFn: (mailboxId: number) =>
      request(
        `/api/v1/org/departments/${selectedDeptId}/members/${mailboxId}`,
        { method: "DELETE" },
      ),
    onSuccess: () => {
      toast.success(
        t("org.departments.member_removed", { defaultValue: "已移除部门成员" }),
      );
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "department-members", selectedDeptId],
      });
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "departments"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  // --- Groups ---
  const {
    data: groupsData,
    isLoading: groupsLoading,
    error: groupsError,
  } = useQuery({
    queryKey: ["console", "org", "groups"],
    enabled: canRead,
    queryFn: ({ signal }) =>
      request<{ groups?: OrgGroup[] }>("/api/v1/org/groups", { signal }),
  });
  const groups = useMemo(() => groupsData?.groups ?? [], [groupsData]);

  const [selectedGroupId, setSelectedGroupId] = useState<number | null>(null);
  const selectedGroup = useMemo(
    () => groups.find((g) => g.id === selectedGroupId) ?? null,
    [groups, selectedGroupId],
  );

  const { data: groupMembersData, isLoading: groupMembersLoading } = useQuery({
    queryKey: ["console", "org", "group-members", selectedGroupId],
    enabled: canRead && selectedGroupId !== null,
    queryFn: ({ signal }) =>
      request<{ members?: GroupMember[] }>(
        `/api/v1/org/groups/${selectedGroupId}/members`,
        { signal },
      ),
  });
  const groupMembers = groupMembersData?.members ?? [];

  // Group editor dialog state
  const [groupDialogOpen, setGroupDialogOpen] = useState(false);
  const [editingGroup, setEditingGroup] = useState<OrgGroup | null>(null);
  const [groupName, setGroupName] = useState("");
  const [groupSlug, setGroupSlug] = useState("");
  const [groupSlugTouched, setGroupSlugTouched] = useState(false);
  const [groupDescription, setGroupDescription] = useState("");
  const [groupAliasEmail, setGroupAliasEmail] = useState("");
  const [groupSyncAlias, setGroupSyncAlias] = useState(false);
  const [groupDeleteTarget, setGroupDeleteTarget] = useState<OrgGroup | null>(
    null,
  );

  // Add group member state
  const [groupMemberMailboxId, setGroupMemberMailboxId] = useState<string>("");
  const [groupMemberRole, setGroupMemberRole] = useState<"member" | "owner">(
    "member",
  );

  const openCreateGroup = () => {
    setEditingGroup(null);
    setGroupName("");
    setGroupSlug("");
    setGroupSlugTouched(false);
    setGroupDescription("");
    setGroupAliasEmail("");
    setGroupSyncAlias(false);
    setGroupDialogOpen(true);
  };

  const openEditGroup = (group: OrgGroup) => {
    setEditingGroup(group);
    setGroupName(group.name);
    setGroupSlug(group.slug);
    setGroupSlugTouched(true);
    setGroupDescription(group.description ?? "");
    setGroupAliasEmail(group.alias_email ?? "");
    setGroupSyncAlias(Boolean(group.sync_alias));
    setGroupDialogOpen(true);
  };

  const saveGroupMutation = useMutation({
    mutationFn: async () => {
      const payload = {
        name: groupName.trim(),
        slug: (groupSlug.trim() || slugify(groupName)).toLowerCase(),
        description: groupDescription.trim(),
        alias_email: groupAliasEmail.trim() || null,
        sync_alias: groupSyncAlias,
      };
      if (editingGroup) {
        return request(`/api/v1/org/groups/${editingGroup.id}`, {
          method: "PUT",
          body: payload,
        });
      }
      return request("/api/v1/org/groups", {
        method: "POST",
        body: payload,
      });
    },
    onSuccess: () => {
      toast.success(
        editingGroup
          ? t("org.groups.updated", { defaultValue: "群组已更新" })
          : t("org.groups.created", { defaultValue: "群组已创建" }),
      );
      setGroupDialogOpen(false);
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "groups"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const deleteGroupMutation = useMutation({
    mutationFn: (id: number) =>
      request(`/api/v1/org/groups/${id}`, { method: "DELETE" }),
    onSuccess: (_data, id) => {
      toast.success(t("org.groups.deleted", { defaultValue: "群组已删除" }));
      if (selectedGroupId === id) setSelectedGroupId(null);
      setGroupDeleteTarget(null);
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "groups"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const addGroupMemberMutation = useMutation({
    mutationFn: () =>
      request(`/api/v1/org/groups/${selectedGroupId}/members`, {
        method: "POST",
        body: {
          mailbox_id: Number(groupMemberMailboxId),
          role: groupMemberRole,
        },
      }),
    onSuccess: () => {
      toast.success(
        t("org.groups.member_added", { defaultValue: "已添加群组成员" }),
      );
      setGroupMemberMailboxId("");
      setGroupMemberRole("member");
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "group-members", selectedGroupId],
      });
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "groups"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  const removeGroupMemberMutation = useMutation({
    mutationFn: (mailboxId: number) =>
      request(`/api/v1/org/groups/${selectedGroupId}/members/${mailboxId}`, {
        method: "DELETE",
      }),
    onSuccess: () => {
      toast.success(
        t("org.groups.member_removed", { defaultValue: "已移除群组成员" }),
      );
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "group-members", selectedGroupId],
      });
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "groups"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  // --- Directory Visibility ---
  const {
    data: visibilityData,
    isLoading: visibilityLoading,
    error: visibilityError,
  } = useQuery({
    queryKey: ["console", "org", "directory-settings"],
    enabled: canRead,
    queryFn: ({ signal }) =>
      request<{ visibility_policy: DirectoryVisibilityPolicy }>(
        "/api/v1/org/directory-settings",
        { signal },
      ),
  });

  const savedPolicy: DirectoryVisibilityPolicy =
    visibilityData?.visibility_policy ?? "all";
  const [policyDraft, setPolicyDraft] =
    useState<DirectoryVisibilityPolicy>("all");

  useEffect(() => {
    if (visibilityData?.visibility_policy) {
      setPolicyDraft(visibilityData.visibility_policy);
    }
  }, [visibilityData?.visibility_policy]);

  const saveVisibilityMutation = useMutation({
    mutationFn: (policy: DirectoryVisibilityPolicy) =>
      request<{ visibility_policy: DirectoryVisibilityPolicy }>(
        "/api/v1/org/directory-settings",
        {
          method: "PUT",
          body: { visibility_policy: policy },
        },
      ),
    onSuccess: () => {
      toast.success(
        t("org.visibility.saved", { defaultValue: "通讯录可见性策略已保存" }),
      );
      void queryClient.invalidateQueries({
        queryKey: ["console", "org", "directory-settings"],
      });
    },
    onError: (err) => toast.error(errorMessage(err)),
  });

  if (!canRead) {
    return <ForbiddenState />;
  }

  const tabs: ConsoleTabItem<OrgTab>[] = [
    {
      id: "departments",
      label: t("org.tabs.departments", { defaultValue: "部门" }),
      icon: FolderTree,
      count: departments.length,
    },
    {
      id: "groups",
      label: t("org.tabs.groups", { defaultValue: "群组" }),
      icon: Users,
      count: groups.length,
    },
    {
      id: "visibility",
      label: t("org.tabs.visibility", { defaultValue: "通讯录可见性" }),
      icon: Eye,
    },
  ];

  const visibilityOptions: Array<{
    value: DirectoryVisibilityPolicy;
    title: string;
    description: string;
  }> = [
    {
      value: "all",
      title: t("org.visibility.all_title", { defaultValue: "全员可见" }),
      description: t("org.visibility.all_desc", {
        defaultValue: "所有平台成员均可浏览组织架构与同事名片。",
      }),
    },
    {
      value: "domain",
      title: t("org.visibility.domain_title", { defaultValue: "仅同域名可见" }),
      description: t("org.visibility.domain_desc", {
        defaultValue: "成员仅可查看同一邮箱域名下的同事与部门。",
      }),
    },
    {
      value: "department",
      title: t("org.visibility.department_title", {
        defaultValue: "仅本部门可见",
      }),
      description: t("org.visibility.department_desc", {
        defaultValue: "成员仅可查看所属部门内的同事名片。",
      }),
    },
  ];

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("org.title", { defaultValue: "组织架构" })}
        description={t("org.subtitle", {
          defaultValue:
            "管理部门树、协作群组（含邮件别名同步）与通讯录可见性策略。",
        })}
        actions={
          canWrite && activeTab === "departments" ? (
            <Button onClick={() => openCreateDept(null)} size="sm">
              <Plus className="h-4 w-4 mr-1.5" />
              {t("org.departments.create", { defaultValue: "新建部门" })}
            </Button>
          ) : canWrite && activeTab === "groups" ? (
            <Button onClick={openCreateGroup} size="sm">
              <Plus className="h-4 w-4 mr-1.5" />
              {t("org.groups.create", { defaultValue: "新建群组" })}
            </Button>
          ) : undefined
        }
      />

      <ConsoleTabs
        tabs={tabs}
        value={activeTab}
        onChange={setActiveTab}
        ariaLabel={t("org.title", { defaultValue: "组织架构" })}
      />

      {activeTab === "departments" && (
        <div className="grid gap-6 lg:grid-cols-12">
          <Card className={cn("lg:col-span-7", CONSOLE_CARD_CLASS)}>
            <CardHeader>
              <CardTitle className="text-[15px] font-semibold">
                {t("org.departments.tree_title", { defaultValue: "部门树" })}
              </CardTitle>
              <CardDescription>
                {t("org.departments.tree_desc", {
                  defaultValue: "点击部门查看或管理部门成员。",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent>
              {departmentsError ? (
                <InlineAlert
                  variant="destructive"
                  message={errorMessage(departmentsError)}
                />
              ) : departmentsLoading ? (
                <div className="py-8 text-center text-sm text-muted-foreground">
                  {t("common.loading", { defaultValue: "加载中..." })}
                </div>
              ) : departmentNodes.length === 0 ? (
                <EmptyState
                  icon={<Building2 className="h-6 w-6" />}
                  title={t("org.departments.empty_title", {
                    defaultValue: "暂无部门",
                  })}
                  description={t("org.departments.empty_desc", {
                    defaultValue: "创建第一个部门以组织成员与通讯录层级。",
                  })}
                />
              ) : (
                <div className="divide-y divide-[var(--console-border,var(--border))] rounded-lg border border-[var(--console-border,var(--border))]">
                  {departmentNodes.map((dept) => {
                    const isSelected = dept.id === selectedDeptId;
                    return (
                      <div
                        key={dept.id}
                        data-testid={`dept-row-${dept.id}`}
                        className={cn(
                          "relative flex items-center justify-between gap-2 px-3 py-2.5 transition-colors",
                          isSelected
                            ? "bg-[var(--console-nav-active,var(--accent))] before:absolute before:left-0 before:top-1.5 before:bottom-1.5 before:w-0.5 before:rounded-full before:bg-foreground"
                            : "hover:bg-muted/40",
                        )}
                      >
                        <button
                          type="button"
                          aria-pressed={isSelected}
                          onClick={() => setSelectedDeptId(dept.id)}
                          className="flex min-w-0 flex-1 items-center gap-2 text-left"
                          style={{ paddingLeft: `${dept.depth * 18}px` }}
                        >
                          <div className="min-w-0">
                            <div className="flex items-center gap-2">
                              <span className="truncate font-medium text-sm text-foreground">
                                {dept.name}
                              </span>
                              <span className="text-xs font-mono text-muted-foreground">
                                {dept.slug}
                              </span>
                            </div>
                            {dept.manager_email && (
                              <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                                <span>
                                  {t("org.departments.manager_label", {
                                    defaultValue: "负责人",
                                  })}
                                  : {dept.manager_email}
                                </span>
                              </div>
                            )}
                          </div>
                        </button>
                        <div className="flex items-center gap-1 shrink-0">
                          <Badge
                            variant="secondary"
                            className="text-xs tabular-nums"
                          >
                            {dept.member_count ?? 0}
                          </Badge>
                          {canWrite && (
                            <>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                aria-label={t("org.departments.add_child", {
                                  defaultValue: "添加子部门",
                                })}
                                onClick={() => openCreateDept(dept.id)}
                              >
                                <Plus className="h-3.5 w-3.5" />
                              </Button>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                aria-label={t("org.departments.edit", {
                                  defaultValue: "编辑部门",
                                })}
                                onClick={() => openEditDept(dept)}
                              >
                                <Pencil className="h-3.5 w-3.5" />
                              </Button>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                aria-label={t("org.departments.delete", {
                                  defaultValue: "删除部门",
                                })}
                                onClick={() => setDeptDeleteTarget(dept)}
                              >
                                <Trash2 className="h-3.5 w-3.5 text-destructive" />
                              </Button>
                            </>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </CardContent>
          </Card>

          <Card className={cn("lg:col-span-5", CONSOLE_CARD_CLASS)}>
            <CardHeader>
              <CardTitle className="text-[15px] font-semibold">
                {selectedDept
                  ? t("org.departments.members_of", {
                      defaultValue: "{{name}} · 成员",
                      name: selectedDept.name,
                    })
                  : t("org.departments.members_title", {
                      defaultValue: "部门成员",
                    })}
              </CardTitle>
              <CardDescription>
                {selectedDept
                  ? t("org.departments.members_desc", {
                      defaultValue: "分配或移除该部门下的邮箱成员。",
                    })
                  : t("org.departments.select_prompt", {
                      defaultValue: "请在左侧选择一个部门。",
                    })}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {selectedDept && canWrite && (
                <div className="space-y-2 rounded-lg border border-[var(--console-border,var(--border))] bg-muted/30 p-3">
                  <div className="grid gap-2">
                    <Select
                      value={deptMemberMailboxId}
                      onValueChange={setDeptMemberMailboxId}
                    >
                      <SelectTrigger
                        aria-label={t("org.departments.select_mailbox", {
                          defaultValue: "选择邮箱成员",
                        })}
                      >
                        <SelectValue
                          placeholder={t("org.departments.select_mailbox", {
                            defaultValue: "选择邮箱成员",
                          })}
                        />
                      </SelectTrigger>
                      <SelectContent>
                        {mailboxes.map((mb) => (
                          <SelectItem key={mb.id} value={String(mb.id)}>
                            {mb.display_name
                              ? `${mb.display_name} (${mb.email})`
                              : mb.email}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <Input
                      value={deptMemberTitle}
                      onChange={(e) => setDeptMemberTitle(e.target.value)}
                      placeholder={t(
                        "org.departments.member_title_placeholder",
                        {
                          defaultValue: "职位 / 头衔（可选）",
                        },
                      )}
                    />
                    <div className="flex items-center justify-between">
                      <span className="text-xs text-muted-foreground">
                        {t("org.departments.is_primary", {
                          defaultValue: "设为主部门",
                        })}
                      </span>
                      <Switch
                        checked={deptMemberPrimary}
                        onCheckedChange={setDeptMemberPrimary}
                      />
                    </div>
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    className="w-full"
                    disabled={
                      !deptMemberMailboxId || addDeptMemberMutation.isPending
                    }
                    onClick={() => addDeptMemberMutation.mutate()}
                  >
                    <UserPlus className="h-4 w-4 mr-1.5" />
                    {t("org.departments.add_member", {
                      defaultValue: "添加成员",
                    })}
                  </Button>
                </div>
              )}

              {selectedDept && (
                <>
                  {deptMembersLoading ? (
                    <div className="py-6 text-center text-sm text-muted-foreground">
                      {t("common.loading", { defaultValue: "加载中..." })}
                    </div>
                  ) : deptMembers.length === 0 ? (
                    <div className="py-6 text-center text-sm text-muted-foreground">
                      {t("org.departments.no_members", {
                        defaultValue: "该部门暂无成员。",
                      })}
                    </div>
                  ) : (
                    <div className="divide-y divide-[var(--console-border,var(--border))] rounded-lg border border-[var(--console-border,var(--border))]">
                      {deptMembers.map((member) => (
                        <div
                          key={member.mailbox_id}
                          className="flex items-center justify-between gap-2 px-3 py-2"
                        >
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <span className="truncate text-sm font-medium text-foreground">
                                {member.display_name || member.email}
                              </span>
                              {member.is_primary && (
                                <Badge
                                  variant="secondary"
                                  className="text-[10px]"
                                >
                                  {t("org.departments.primary_badge", {
                                    defaultValue: "主部门",
                                  })}
                                </Badge>
                              )}
                            </div>
                            <p className="truncate text-xs text-muted-foreground">
                              {member.email}
                              {member.title ? ` · ${member.title}` : ""}
                            </p>
                          </div>
                          {canWrite && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon"
                              aria-label={t("org.departments.remove_member", {
                                defaultValue: "移除成员",
                              })}
                              onClick={() => setDeptMemberRemoveTarget(member)}
                            >
                              <UserMinus className="h-3.5 w-3.5 text-destructive" />
                            </Button>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      {activeTab === "groups" && (
        <div className="grid gap-6 lg:grid-cols-12">
          <Card className={cn("lg:col-span-7", CONSOLE_CARD_CLASS)}>
            <CardHeader>
              <CardTitle className="text-[15px] font-semibold">
                {t("org.groups.list_title", { defaultValue: "群组列表" })}
              </CardTitle>
              <CardDescription>
                {t("org.groups.list_desc", {
                  defaultValue: "支持绑定邮件别名并同步投递规则。",
                })}
              </CardDescription>
            </CardHeader>
            <CardContent>
              {groupsError ? (
                <InlineAlert
                  variant="destructive"
                  message={errorMessage(groupsError)}
                />
              ) : groupsLoading ? (
                <div className="py-8 text-center text-sm text-muted-foreground">
                  {t("common.loading", { defaultValue: "加载中..." })}
                </div>
              ) : groups.length === 0 ? (
                <EmptyState
                  icon={<Users className="h-6 w-6" />}
                  title={t("org.groups.empty_title", {
                    defaultValue: "暂无群组",
                  })}
                  description={t("org.groups.empty_desc", {
                    defaultValue: "创建跨部门项目组或邮件列表群组。",
                  })}
                />
              ) : (
                <div className="divide-y divide-[var(--console-border,var(--border))] rounded-lg border border-[var(--console-border,var(--border))]">
                  {groups.map((group) => {
                    const isSelected = group.id === selectedGroupId;
                    return (
                      <div
                        key={group.id}
                        data-testid={`group-row-${group.id}`}
                        className={cn(
                          "flex items-center justify-between gap-2 px-3 py-2.5 transition-colors",
                          isSelected ? "bg-accent/60" : "hover:bg-muted/40",
                        )}
                      >
                        <button
                          type="button"
                          onClick={() => setSelectedGroupId(group.id)}
                          className="min-w-0 flex-1 text-left"
                        >
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="truncate font-medium text-sm text-foreground">
                              {group.name}
                            </span>
                            <span className="text-xs font-mono text-muted-foreground">
                              {group.slug}
                            </span>
                            {group.sync_alias && group.alias_email && (
                              <Badge variant="outline" className="text-[11px]">
                                {group.alias_email}
                              </Badge>
                            )}
                          </div>
                          {group.description && (
                            <p className="truncate text-xs text-muted-foreground mt-0.5">
                              {group.description}
                            </p>
                          )}
                        </button>
                        <div className="flex items-center gap-1 shrink-0">
                          <Badge
                            variant="secondary"
                            className="text-xs tabular-nums"
                          >
                            {group.member_count ?? 0}
                          </Badge>
                          {canWrite && (
                            <>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                aria-label={t("org.groups.edit", {
                                  defaultValue: "编辑群组",
                                })}
                                onClick={() => openEditGroup(group)}
                              >
                                <Pencil className="h-3.5 w-3.5" />
                              </Button>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                aria-label={t("org.groups.delete", {
                                  defaultValue: "删除群组",
                                })}
                                onClick={() => setGroupDeleteTarget(group)}
                              >
                                <Trash2 className="h-3.5 w-3.5 text-destructive" />
                              </Button>
                            </>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </CardContent>
          </Card>

          <Card className={cn("lg:col-span-5", CONSOLE_CARD_CLASS)}>
            <CardHeader>
              <CardTitle className="text-[15px] font-semibold">
                {selectedGroup
                  ? t("org.groups.members_of", {
                      defaultValue: "{{name}} · 成员",
                      name: selectedGroup.name,
                    })
                  : t("org.groups.members_title", { defaultValue: "群组成员" })}
              </CardTitle>
              <CardDescription>
                {selectedGroup
                  ? t("org.groups.members_desc", {
                      defaultValue: "管理群组成员与所有者角色。",
                    })
                  : t("org.groups.select_prompt", {
                      defaultValue: "请在左侧选择一个群组。",
                    })}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {selectedGroup && canWrite && (
                <div className="space-y-2 rounded-lg border border-[var(--console-border,var(--border))] bg-muted/30 p-3">
                  <Select
                    value={groupMemberMailboxId}
                    onValueChange={setGroupMemberMailboxId}
                  >
                    <SelectTrigger
                      aria-label={t("org.groups.select_mailbox", {
                        defaultValue: "选择邮箱成员",
                      })}
                    >
                      <SelectValue
                        placeholder={t("org.groups.select_mailbox", {
                          defaultValue: "选择邮箱成员",
                        })}
                      />
                    </SelectTrigger>
                    <SelectContent>
                      {mailboxes.map((mb) => (
                        <SelectItem key={mb.id} value={String(mb.id)}>
                          {mb.display_name
                            ? `${mb.display_name} (${mb.email})`
                            : mb.email}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <Select
                    value={groupMemberRole}
                    onValueChange={(v) =>
                      setGroupMemberRole(v as "member" | "owner")
                    }
                  >
                    <SelectTrigger
                      aria-label={t("org.groups.member_role", {
                        defaultValue: "成员角色",
                      })}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="member">
                        {t("org.groups.role_member", { defaultValue: "成员" })}
                      </SelectItem>
                      <SelectItem value="owner">
                        {t("org.groups.role_owner", { defaultValue: "所有者" })}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                  <Button
                    type="button"
                    size="sm"
                    className="w-full"
                    disabled={
                      !groupMemberMailboxId || addGroupMemberMutation.isPending
                    }
                    onClick={() => addGroupMemberMutation.mutate()}
                  >
                    <UserPlus className="h-4 w-4 mr-1.5" />
                    {t("org.groups.add_member", { defaultValue: "添加成员" })}
                  </Button>
                </div>
              )}

              {selectedGroup && (
                <>
                  {groupMembersLoading ? (
                    <div className="py-6 text-center text-sm text-muted-foreground">
                      {t("common.loading", { defaultValue: "加载中..." })}
                    </div>
                  ) : groupMembers.length === 0 ? (
                    <div className="py-6 text-center text-sm text-muted-foreground">
                      {t("org.groups.no_members", {
                        defaultValue: "该群组暂无成员。",
                      })}
                    </div>
                  ) : (
                    <div className="divide-y divide-[var(--console-border,var(--border))] rounded-lg border border-[var(--console-border,var(--border))]">
                      {groupMembers.map((member) => (
                        <div
                          key={member.mailbox_id}
                          className="flex items-center justify-between gap-2 px-3 py-2"
                        >
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <span className="truncate text-sm font-medium text-foreground">
                                {member.display_name || member.email}
                              </span>
                              <Badge
                                variant="secondary"
                                className="text-[10px]"
                              >
                                {member.role === "owner"
                                  ? t("org.groups.role_owner", {
                                      defaultValue: "所有者",
                                    })
                                  : t("org.groups.role_member", {
                                      defaultValue: "成员",
                                    })}
                              </Badge>
                            </div>
                            <p className="truncate text-xs text-muted-foreground">
                              {member.email}
                            </p>
                          </div>
                          {canWrite && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon"
                              aria-label={t("org.groups.remove_member", {
                                defaultValue: "移除成员",
                              })}
                              onClick={() =>
                                removeGroupMemberMutation.mutate(
                                  member.mailbox_id,
                                )
                              }
                            >
                              <UserMinus className="h-3.5 w-3.5 text-destructive" />
                            </Button>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      {activeTab === "visibility" && (
        <Card className={cn("max-w-2xl", CONSOLE_CARD_CLASS)}>
          <CardHeader>
            <CardTitle className="text-[15px] font-semibold">
              {t("org.visibility.title", { defaultValue: "通讯录可见性策略" })}
            </CardTitle>
            <CardDescription>
              {t("org.visibility.subtitle", {
                defaultValue:
                  "控制成员在工作台组织通讯录中可以浏览的同事范围。",
              })}
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            {visibilityError && (
              <InlineAlert
                variant="destructive"
                message={errorMessage(visibilityError)}
              />
            )}
            {visibilityLoading ? (
              <div className="py-6 text-center text-sm text-muted-foreground">
                {t("common.loading", { defaultValue: "加载中..." })}
              </div>
            ) : (
              <div className="space-y-2.5" role="radiogroup">
                {visibilityOptions.map((option) => {
                  const active = policyDraft === option.value;
                  return (
                    <button
                      key={option.value}
                      type="button"
                      role="radio"
                      aria-checked={active}
                      disabled={!canWrite}
                      data-testid={`visibility-option-${option.value}`}
                      onClick={() => setPolicyDraft(option.value)}
                      className={cn(
                        "w-full rounded-lg border p-4 text-left transition-colors",
                        active
                          ? "border-primary bg-primary/5"
                          : "border-[var(--console-border,var(--border))] hover:bg-muted/40",
                        !canWrite && "opacity-70 cursor-not-allowed",
                      )}
                    >
                      <div className="flex items-center justify-between">
                        <span className="font-medium text-sm text-foreground">
                          {option.title}
                        </span>
                        {active && (
                          <Badge variant="default" className="text-xs">
                            {t("org.visibility.selected", {
                              defaultValue: "已选择",
                            })}
                          </Badge>
                        )}
                      </div>
                      <p className="mt-1 text-xs text-muted-foreground">
                        {option.description}
                      </p>
                    </button>
                  );
                })}
              </div>
            )}
            {canWrite && (
              <div className="flex justify-end pt-2">
                <Button
                  type="button"
                  disabled={
                    policyDraft === savedPolicy ||
                    saveVisibilityMutation.isPending
                  }
                  onClick={() => saveVisibilityMutation.mutate(policyDraft)}
                >
                  {t("action.save", { defaultValue: "保存" })}
                </Button>
              </div>
            )}
          </CardContent>
        </Card>
      )}

      {/* Create / Edit Department Dialog */}
      <Dialog open={deptDialogOpen} onOpenChange={setDeptDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {editingDept
                ? t("org.departments.edit", { defaultValue: "编辑部门" })
                : t("org.departments.create", { defaultValue: "新建部门" })}
            </DialogTitle>
            <DialogDescription>
              {t("org.departments.dialog_desc", {
                defaultValue: "配置部门名称、标识、上级部门与负责人。",
              })}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3 py-2">
            <div className="space-y-1">
              <label className="text-xs font-medium text-foreground">
                {t("org.departments.field_name", { defaultValue: "部门名称" })}
              </label>
              <Input
                value={deptName}
                onChange={(e) => {
                  const v = e.target.value;
                  setDeptName(v);
                  if (!deptSlugTouched) {
                    setDeptSlug(slugify(v));
                  }
                }}
                placeholder={t("org.departments.field_name_placeholder", {
                  defaultValue: "例如：研发部",
                })}
              />
            </div>
            <div className="space-y-1">
              <label className="text-xs font-medium text-foreground">
                {t("org.departments.field_slug", {
                  defaultValue: "标识 (Slug)",
                })}
              </label>
              <Input
                value={deptSlug}
                onChange={(e) => {
                  setDeptSlugTouched(true);
                  setDeptSlug(e.target.value);
                }}
                placeholder="engineering"
              />
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <label className="text-xs font-medium text-foreground">
                  {t("org.departments.field_parent", {
                    defaultValue: "上级部门",
                  })}
                </label>
                <Select value={deptParentId} onValueChange={setDeptParentId}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="none">
                      {t("org.departments.no_parent", {
                        defaultValue: "无（顶级部门）",
                      })}
                    </SelectItem>
                    {departments
                      .filter((d) => d.id !== editingDept?.id)
                      .map((d) => (
                        <SelectItem key={d.id} value={String(d.id)}>
                          {d.name}
                        </SelectItem>
                      ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1">
                <label className="text-xs font-medium text-foreground">
                  {t("org.departments.field_sort", {
                    defaultValue: "排序权重",
                  })}
                </label>
                <Input
                  type="number"
                  className="tabular-nums"
                  value={deptSortOrder}
                  onChange={(e) => setDeptSortOrder(e.target.value)}
                />
              </div>
            </div>
            <div className="space-y-1">
              <label className="text-xs font-medium text-foreground">
                {t("org.departments.field_manager", {
                  defaultValue: "部门负责人",
                })}
              </label>
              <Select value={deptManagerId} onValueChange={setDeptManagerId}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="none">
                    {t("org.departments.no_manager", {
                      defaultValue: "未指定",
                    })}
                  </SelectItem>
                  {mailboxes.map((mb) => (
                    <SelectItem key={mb.id} value={String(mb.id)}>
                      {mb.display_name
                        ? `${mb.display_name} (${mb.email})`
                        : mb.email}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setDeptDialogOpen(false)}
            >
              {t("action.cancel", { defaultValue: "取消" })}
            </Button>
            <Button
              type="button"
              disabled={!deptName.trim() || saveDeptMutation.isPending}
              onClick={() => saveDeptMutation.mutate()}
            >
              {t("action.save", { defaultValue: "保存" })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete Department Confirmation */}
      <Dialog
        open={deptDeleteTarget !== null}
        onOpenChange={(open) => !open && setDeptDeleteTarget(null)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("org.departments.delete_confirm_title", {
                defaultValue: "删除部门",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("org.departments.delete_confirm_desc", {
                defaultValue:
                  "确定删除部门 {{name}}？该部门的成员关联将被移除。",
                name: deptDeleteTarget?.name ?? "",
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setDeptDeleteTarget(null)}
            >
              {t("action.cancel", { defaultValue: "取消" })}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={deleteDeptMutation.isPending}
              onClick={() =>
                deptDeleteTarget &&
                deleteDeptMutation.mutate(deptDeleteTarget.id)
              }
            >
              {t("action.delete", { defaultValue: "删除" })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Create / Edit Group Dialog */}
      <Dialog open={groupDialogOpen} onOpenChange={setGroupDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {editingGroup
                ? t("org.groups.edit", { defaultValue: "编辑群组" })
                : t("org.groups.create", { defaultValue: "新建群组" })}
            </DialogTitle>
            <DialogDescription>
              {t("org.groups.dialog_desc", {
                defaultValue: "配置群组信息与邮件别名同步。",
              })}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3 py-2">
            <div className="space-y-1">
              <label className="text-xs font-medium text-foreground">
                {t("org.groups.field_name", { defaultValue: "群组名称" })}
              </label>
              <Input
                value={groupName}
                onChange={(e) => {
                  const v = e.target.value;
                  setGroupName(v);
                  if (!groupSlugTouched) {
                    setGroupSlug(slugify(v));
                  }
                }}
                placeholder={t("org.groups.field_name_placeholder", {
                  defaultValue: "例如：产品设计组",
                })}
              />
            </div>
            <div className="space-y-1">
              <label className="text-xs font-medium text-foreground">
                {t("org.groups.field_slug", { defaultValue: "标识 (Slug)" })}
              </label>
              <Input
                value={groupSlug}
                onChange={(e) => {
                  setGroupSlugTouched(true);
                  setGroupSlug(e.target.value);
                }}
                placeholder="product-design"
              />
            </div>
            <div className="space-y-1">
              <label className="text-xs font-medium text-foreground">
                {t("org.groups.field_description", { defaultValue: "描述" })}
              </label>
              <Input
                value={groupDescription}
                onChange={(e) => setGroupDescription(e.target.value)}
                placeholder={t("org.groups.field_description_placeholder", {
                  defaultValue: "群组用途说明（可选）",
                })}
              />
            </div>
            <div className="space-y-1">
              <label className="text-xs font-medium text-foreground">
                {t("org.groups.field_alias_email", {
                  defaultValue: "群组邮件别名",
                })}
              </label>
              <Input
                type="email"
                value={groupAliasEmail}
                onChange={(e) => setGroupAliasEmail(e.target.value)}
                placeholder="design@example.test"
              />
            </div>
            <div className="flex items-center justify-between rounded-lg border border-[var(--console-border,var(--border))] p-3">
              <div>
                <div className="text-xs font-medium text-foreground">
                  {t("org.groups.field_sync_alias", {
                    defaultValue: "同步为邮件别名",
                  })}
                </div>
                <p className="text-xs text-muted-foreground">
                  {t("org.groups.field_sync_alias_desc", {
                    defaultValue: "启用后自动将群组成员同步至邮件投递别名。",
                  })}
                </p>
              </div>
              <Switch
                checked={groupSyncAlias}
                onCheckedChange={setGroupSyncAlias}
                aria-label={t("org.groups.field_sync_alias", {
                  defaultValue: "同步为邮件别名",
                })}
              />
            </div>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setGroupDialogOpen(false)}
            >
              {t("action.cancel", { defaultValue: "取消" })}
            </Button>
            <Button
              type="button"
              disabled={!groupName.trim() || saveGroupMutation.isPending}
              onClick={() => saveGroupMutation.mutate()}
            >
              {t("action.save", { defaultValue: "保存" })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Remove Department Member Confirmation */}
      <ConfirmDialog
        open={deptMemberRemoveTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeptMemberRemoveTarget(null);
        }}
        title={t("org.departments.remove_member", {
          defaultValue: "移除成员",
        })}
        description={t("org.departments.remove_member_confirm", {
          defaultValue: "确定从部门中移除成员 {{member}}？",
          member:
            deptMemberRemoveTarget?.display_name ||
            deptMemberRemoveTarget?.email ||
            "",
        })}
        confirmLabel={t("action.remove", { defaultValue: "移除" })}
        destructive
        onConfirm={async () => {
          if (!deptMemberRemoveTarget) return;
          try {
            await removeDeptMemberMutation.mutateAsync(
              deptMemberRemoveTarget.mailbox_id,
            );
            setDeptMemberRemoveTarget(null);
          } catch {
            // error toast handled by mutation onError
          }
        }}
      />

      {/* Delete Group Confirmation */}
      <Dialog
        open={groupDeleteTarget !== null}
        onOpenChange={(open) => !open && setGroupDeleteTarget(null)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("org.groups.delete_confirm_title", {
                defaultValue: "删除群组",
              })}
            </DialogTitle>
            <DialogDescription>
              {t("org.groups.delete_confirm_desc", {
                defaultValue: "确定删除群组 {{name}}？",
                name: groupDeleteTarget?.name ?? "",
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => setGroupDeleteTarget(null)}
            >
              {t("action.cancel", { defaultValue: "取消" })}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={deleteGroupMutation.isPending}
              onClick={() =>
                groupDeleteTarget &&
                deleteGroupMutation.mutate(groupDeleteTarget.id)
              }
            >
              {t("action.delete", { defaultValue: "删除" })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
