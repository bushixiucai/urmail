export type PreviewFolderId =
  | "inbox"
  | "starred"
  | "sent"
  | "drafts"
  | "trash";

export interface PreviewSampleFolder {
  id: PreviewFolderId;
  label: string;
  unreadCount?: number;
}

export interface PreviewSampleEmail {
  id: string;
  folderId: PreviewFolderId;
  subject: string;
  senderName: string;
  senderEmail: string;
  time: string;
  snippet: string;
  bodyParagraphs: string[];
  unread: boolean;
  starred?: boolean;
}

export interface PreviewSampleDataset {
  folders: PreviewSampleFolder[];
  emails: PreviewSampleEmail[];
  searchPlaceholder: string;
  composeLabel: string;
  loginEmailLabel: string;
  loginPasswordLabel: string;
  loginButtonLabel: string;
  loginDefaultTagline: string;
}

const SAMPLE_ZH_CN: PreviewSampleDataset = {
  folders: [
    { id: "inbox", label: "收件箱", unreadCount: 2 },
    { id: "starred", label: "星标邮件" },
    { id: "sent", label: "已发送" },
    { id: "drafts", label: "草稿箱" },
    { id: "trash", label: "已删除" },
  ],
  emails: [
    {
      id: "sample-1",
      folderId: "inbox",
      subject: "Q4 品牌视觉升级与邮件客户端主题评审",
      senderName: "林晓",
      senderEmail: "linxiao@example.cn",
      time: "10:24",
      snippet: "已更新 Vellum 纸面主题的排版间距与登录页背景规范，请查收预览。",
      bodyParagraphs: [
        "你好，",
        "我们已经完成了新一版企业邮箱外观方案的调整，重点优化了列表行高、阅读窗格留白以及品牌主色在未读指示点上的对比度。",
        "请在右侧预览窗格中切换桌面与移动端视图，确认圆角、字体栈与暗色模式下的视觉一致性。",
      ],
      unread: true,
      starred: true,
    },
    {
      id: "sample-2",
      folderId: "inbox",
      subject: "域名 SPF 与 DKIM 密钥轮换完成通知",
      senderName: "系统安全中心",
      senderEmail: "security@example.cn",
      time: "昨天",
      snippet: "example.cn 的 DKIM 2048 位签名已自动发布并通过 DNSSEC 校验。",
      bodyParagraphs: [
        "管理员您好：",
        "系统已于今日凌晨完成 example.cn 域名的季度 DKIM 密钥轮换，当前投递状态健康，DMARC 对齐率保持在 99.8%。",
        "无需人工干预，您可以随时在控制台查看详细投递报告。",
      ],
      unread: true,
    },
    {
      id: "sample-3",
      folderId: "inbox",
      subject: "周五团队周会纪要与下周排期",
      senderName: "陈默",
      senderEmail: "chenmo@example.cn",
      time: "周一",
      snippet: "附上本周产品发布清单与客户反馈整理，下周重点跟进自定义外观上线。",
      bodyParagraphs: [
        "各位同事：",
        "本周五周会重点同步了自定义外观与域名级品牌继承的测试进展，目前全部单元测试均已通过。",
        "下周我们将安排灰度验证，欢迎在邮件中直接回复补充意见。",
      ],
      unread: false,
    },
  ],
  searchPlaceholder: "搜索邮件、发件人或主题…",
  composeLabel: "写邮件",
  loginEmailLabel: "邮箱地址",
  loginPasswordLabel: "密码",
  loginButtonLabel: "登录邮箱",
  loginDefaultTagline: "安全、私密、自主可控的企业邮箱",
};

const SAMPLE_EN: PreviewSampleDataset = {
  folders: [
    { id: "inbox", label: "Inbox", unreadCount: 2 },
    { id: "starred", label: "Starred" },
    { id: "sent", label: "Sent" },
    { id: "drafts", label: "Drafts" },
    { id: "trash", label: "Trash" },
  ],
  emails: [
    {
      id: "sample-1",
      folderId: "inbox",
      subject: "Q4 Brand Refresh & Webmail Theme Review",
      senderName: "Claire Lin",
      senderEmail: "claire@example.com",
      time: "10:24",
      snippet:
        "Updated Vellum paper spacing and login backdrop presets—ready for your review.",
      bodyParagraphs: [
        "Hi team,",
        "We have wrapped up the latest brand customization pass, refining list row rhythm, reading pane contrast, and primary color accents on unread indicators.",
        "Toggle between desktop and mobile viewports in the preview toolbar to verify radius, font stack, and dark mode balance.",
      ],
      unread: true,
      starred: true,
    },
    {
      id: "sample-2",
      folderId: "inbox",
      subject: "Automated DKIM Key Rotation Completed",
      senderName: "Security Operations",
      senderEmail: "security@example.com",
      time: "Yesterday",
      snippet:
        "The 2048-bit DKIM selector for example.com is published and verified via DNSSEC.",
      bodyParagraphs: [
        "Hello Admin,",
        "Scheduled quarterly DKIM rotation for example.com completed without interruption. DMARC alignment remains at 99.8%.",
        "No manual action is required; full delivery metrics remain available in the console.",
      ],
      unread: true,
    },
    {
      id: "sample-3",
      folderId: "inbox",
      subject: "Weekly Sync Notes & Upcoming Release Schedule",
      senderName: "Marcus Chen",
      senderEmail: "marcus@example.com",
      time: "Mon",
      snippet:
        "Sharing this week's release checklist and customer feedback ahead of next week's rollout.",
      bodyParagraphs: [
        "Hi everyone,",
        "Attached are the notes from Friday's sync covering domain-scoped appearance inheritance and theme customizer polish.",
        "Reply directly to this thread if you would like to add items to next week's agenda.",
      ],
      unread: false,
    },
  ],
  searchPlaceholder: "Search mail, people, or subjects...",
  composeLabel: "Compose",
  loginEmailLabel: "Email address",
  loginPasswordLabel: "Password",
  loginButtonLabel: "Sign in",
  loginDefaultTagline: "Private, self-hosted email for your domain",
};

export function getPreviewSampleData(locale: string): PreviewSampleDataset {
  return locale.toLowerCase().startsWith("zh") ? SAMPLE_ZH_CN : SAMPLE_EN;
}
