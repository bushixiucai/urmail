export type MailSourceProvider = "gmail" | "msgraph" | "generic_imap_smtp";
export type MailSourceTlsMode = "tls" | "starttls" | "none";

export interface MailSourceServerPreset {
  id: string;
  labelKey: string;
  fallbackLabel: string;
  provider: MailSourceProvider;
  imapHost: string;
  imapPort: number;
  imapTlsMode: MailSourceTlsMode;
  smtpHost: string;
  smtpPort: number;
  smtpTlsMode: MailSourceTlsMode;
  helpKey?: string;
}

export const MAIL_SOURCE_SERVER_PRESETS: MailSourceServerPreset[] = [
  {
    id: "qq",
    labelKey: "webmail_next.external_mail.presets.qq",
    fallbackLabel: "QQ Mail",
    provider: "generic_imap_smtp",
    imapHost: "imap.qq.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.qq.com",
    smtpPort: 465,
    smtpTlsMode: "tls",
    helpKey: "webmail_next.external_mail.presets.auth_code_hint",
  },
  {
    id: "163",
    labelKey: "webmail_next.external_mail.presets.netease_163",
    fallbackLabel: "NetEase 163",
    provider: "generic_imap_smtp",
    imapHost: "imap.163.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.163.com",
    smtpPort: 465,
    smtpTlsMode: "tls",
    helpKey: "webmail_next.external_mail.presets.auth_code_hint",
  },
  {
    id: "126",
    labelKey: "webmail_next.external_mail.presets.netease_126",
    fallbackLabel: "NetEase 126",
    provider: "generic_imap_smtp",
    imapHost: "imap.126.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.126.com",
    smtpPort: 465,
    smtpTlsMode: "tls",
    helpKey: "webmail_next.external_mail.presets.auth_code_hint",
  },
  {
    id: "aliyun",
    labelKey: "webmail_next.external_mail.presets.aliyun",
    fallbackLabel: "Alibaba Enterprise Mail",
    provider: "generic_imap_smtp",
    imapHost: "imap.qiye.aliyun.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.qiye.aliyun.com",
    smtpPort: 465,
    smtpTlsMode: "tls",
  },
  {
    id: "exmail_qq",
    labelKey: "webmail_next.external_mail.presets.exmail_qq",
    fallbackLabel: "Tencent Exmail",
    provider: "generic_imap_smtp",
    imapHost: "imap.exmail.qq.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.exmail.qq.com",
    smtpPort: 465,
    smtpTlsMode: "tls",
  },
  {
    id: "icloud",
    labelKey: "webmail_next.external_mail.presets.icloud",
    fallbackLabel: "iCloud",
    provider: "generic_imap_smtp",
    imapHost: "imap.mail.me.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.mail.me.com",
    smtpPort: 587,
    smtpTlsMode: "starttls",
    helpKey: "webmail_next.external_mail.presets.app_password_hint",
  },
  {
    id: "fastmail",
    labelKey: "webmail_next.external_mail.presets.fastmail",
    fallbackLabel: "Fastmail",
    provider: "generic_imap_smtp",
    imapHost: "imap.fastmail.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.fastmail.com",
    smtpPort: 465,
    smtpTlsMode: "tls",
    helpKey: "webmail_next.external_mail.presets.app_password_hint",
  },
  {
    id: "gmail_app",
    labelKey: "webmail_next.external_mail.presets.gmail_app",
    fallbackLabel: "Gmail (App Password)",
    provider: "generic_imap_smtp",
    imapHost: "imap.gmail.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.gmail.com",
    smtpPort: 465,
    smtpTlsMode: "tls",
    helpKey: "webmail_next.external_mail.presets.app_password_hint",
  },
  {
    id: "outlook_app",
    labelKey: "webmail_next.external_mail.presets.outlook_app",
    fallbackLabel: "Outlook (App Password)",
    provider: "generic_imap_smtp",
    imapHost: "outlook.office365.com",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "smtp.office365.com",
    smtpPort: 587,
    smtpTlsMode: "starttls",
    helpKey: "webmail_next.external_mail.presets.app_password_hint",
  },
  {
    id: "custom",
    labelKey: "webmail_next.external_mail.presets.custom",
    fallbackLabel: "Custom IMAP/SMTP",
    provider: "generic_imap_smtp",
    imapHost: "",
    imapPort: 993,
    imapTlsMode: "tls",
    smtpHost: "",
    smtpPort: 465,
    smtpTlsMode: "tls",
  },
];
