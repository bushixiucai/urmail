import {
  createContext,
  createElement,
  useContext,
  type ReactNode,
} from "react";

// ---------------------------------------------------------------------------
// Mail App Data Types & Hooks
// ---------------------------------------------------------------------------

export interface MailboxFolderItem {
  name: string;
  name_enc?: string;
  delimiter?: string;
  attributes?: string[];
  unread?: number;
  total?: number;
  accountId?: string;
  accountLabel?: string;
  provider?: string;
}

export interface MailboxesData {
  folders: MailboxFolderItem[];
  activeFolder: string;
  selectedAccountId?: string | null;
  isLoading: boolean;
  selectFolder?: (folder: string, accountId?: string | null) => void;
  refresh?: () => void;
}

export interface MailMessageSummary {
  uid: number;
  uid_validity?: number;
  folder?: string;
  subject: string;
  sender: string;
  senderEmail: string;
  recipients?: string[];
  date?: string;
  snippet?: string;
  isUnread: boolean;
  isStarred: boolean;
  hasAttachments: boolean;
  flags?: string[];
}

export interface MessageListQuery {
  folder: string;
  search?: string;
  unreadOnly?: boolean;
  sortBy?: string;
  sortOrder?: string;
}

export interface MessageListData {
  messages: MailMessageSummary[];
  query: MessageListQuery;
  selectedUids: number[];
  isLoading: boolean;
  hasMore?: boolean;
  selectMessage?: (uid: number) => void;
  refresh?: () => void;
}

export interface ActiveMessageDetail {
  uid: number;
  uid_validity?: number;
  folder: string;
  subject: string;
  from?: string;
  to?: string[];
  cc?: string[];
  date?: string;
  text?: string;
  html?: string;
  flags?: string[];
  attachments?: Array<{
    part_id?: string;
    filename: string;
    content_type?: string;
    size?: number;
    [key: string]: unknown;
  }>;
}

export interface ActiveMessageData {
  message: ActiveMessageDetail | null;
  isLoading: boolean;
  reply?: () => void;
  replyAll?: () => void;
  forward?: () => void;
  deleteMessage?: () => void;
}

export interface ComposeDraftState {
  isOpen: boolean;
  draftUid?: number;
  to: string[];
  cc: string[];
  bcc: string[];
  subject: string;
  text: string;
  html: string;
  isPlainText: boolean;
  attachments: Array<{
    id: string;
    filename: string;
    contentType: string;
    size: number;
    [key: string]: unknown;
  }>;
  isSaving?: boolean;
  isSending?: boolean;
}

export interface ComposeDraftData {
  draft: ComposeDraftState | null;
  updateDraft?: (patch: Partial<ComposeDraftState>) => void;
  appendBody?: (text: string) => void;
}

const DEFAULT_MAILBOXES: MailboxesData = {
  folders: [],
  activeFolder: "INBOX",
  selectedAccountId: null,
  isLoading: false,
};

const DEFAULT_MESSAGE_LIST: MessageListData = {
  messages: [],
  query: { folder: "INBOX" },
  selectedUids: [],
  isLoading: false,
};

const DEFAULT_ACTIVE_MESSAGE: ActiveMessageData = {
  message: null,
  isLoading: false,
};

const DEFAULT_COMPOSE_DRAFT: ComposeDraftData = {
  draft: null,
};

const MailboxesContext = createContext<MailboxesData>(DEFAULT_MAILBOXES);
const MessageListContext = createContext<MessageListData>(DEFAULT_MESSAGE_LIST);
const ActiveMessageContext = createContext<ActiveMessageData>(
  DEFAULT_ACTIVE_MESSAGE,
);
const ComposeDraftContext = createContext<ComposeDraftData>(
  DEFAULT_COMPOSE_DRAFT,
);

export interface MailAppDataProviderProps {
  mailboxes?: MailboxesData;
  messageList?: MessageListData;
  activeMessage?: ActiveMessageData;
  composeDraft?: ComposeDraftData;
  children: ReactNode;
}

export function MailAppDataProvider({
  mailboxes = DEFAULT_MAILBOXES,
  messageList = DEFAULT_MESSAGE_LIST,
  activeMessage = DEFAULT_ACTIVE_MESSAGE,
  composeDraft = DEFAULT_COMPOSE_DRAFT,
  children,
}: MailAppDataProviderProps) {
  return createElement(
    MailboxesContext.Provider,
    { value: mailboxes },
    createElement(
      MessageListContext.Provider,
      { value: messageList },
      createElement(
        ActiveMessageContext.Provider,
        { value: activeMessage },
        createElement(
          ComposeDraftContext.Provider,
          { value: composeDraft },
          children,
        ),
      ),
    ),
  );
}

export function useMailboxes(): MailboxesData {
  return useContext(MailboxesContext);
}

export function useMessageList(): MessageListData {
  return useContext(MessageListContext);
}

export function useActiveMessage(): ActiveMessageData {
  return useContext(ActiveMessageContext);
}

export function useComposeDraft(): ComposeDraftData {
  return useContext(ComposeDraftContext);
}

// ---------------------------------------------------------------------------
// Calendar App Data Types & Hooks
// ---------------------------------------------------------------------------

export interface CalendarSourceItem {
  id: string;
  name: string;
  color?: string;
  readOnly?: boolean;
  visible?: boolean;
  provider?: string;
}

export interface CalendarsData {
  calendars: CalendarSourceItem[];
  activeCalendarId: string | null;
  isLoading: boolean;
  toggleCalendar?: (id: string) => void;
}

export interface CalendarEventItem {
  uid: string;
  calendar_id?: string;
  summary: string;
  description?: string;
  location?: string;
  start: string;
  end: string;
  all_day?: boolean;
}

export interface CalendarEventsData {
  events: CalendarEventItem[];
  selectedEvent: CalendarEventItem | null;
  rangeStart?: string;
  rangeEnd?: string;
  isLoading: boolean;
  selectEvent?: (event: CalendarEventItem | null) => void;
  refresh?: () => void;
}

const DEFAULT_CALENDARS: CalendarsData = {
  calendars: [],
  activeCalendarId: null,
  isLoading: false,
};

const DEFAULT_CALENDAR_EVENTS: CalendarEventsData = {
  events: [],
  selectedEvent: null,
  isLoading: false,
};

const CalendarsContext = createContext<CalendarsData>(DEFAULT_CALENDARS);
const CalendarEventsContext = createContext<CalendarEventsData>(
  DEFAULT_CALENDAR_EVENTS,
);

export interface CalendarAppDataProviderProps {
  calendars?: CalendarsData;
  events?: CalendarEventsData;
  children: ReactNode;
}

export function CalendarAppDataProvider({
  calendars = DEFAULT_CALENDARS,
  events = DEFAULT_CALENDAR_EVENTS,
  children,
}: CalendarAppDataProviderProps) {
  return createElement(
    CalendarsContext.Provider,
    { value: calendars },
    createElement(CalendarEventsContext.Provider, { value: events }, children),
  );
}

export function useCalendars(): CalendarsData {
  return useContext(CalendarsContext);
}

export function useCalendarEvents(): CalendarEventsData {
  return useContext(CalendarEventsContext);
}

// ---------------------------------------------------------------------------
// Contacts App Data Types & Hooks
// ---------------------------------------------------------------------------

export interface AddressBookSourceItem {
  id: string;
  name: string;
  count?: number;
  readOnly?: boolean;
  provider?: string;
}

export interface AddressBooksData {
  addressBooks: AddressBookSourceItem[];
  activeAddressBookId: string | null;
  isLoading: boolean;
  selectAddressBook?: (id: string) => void;
}

export interface ContactDetailItem {
  id?: number | string;
  display_name: string;
  emails: string[];
  phones?: string[];
  organization?: string;
  title?: string;
  notes?: string;
}

export interface ContactDetailData {
  contact: ContactDetailItem | null;
  isLoading: boolean;
  composeTo?: (email: string) => void;
}

const DEFAULT_ADDRESS_BOOKS: AddressBooksData = {
  addressBooks: [],
  activeAddressBookId: null,
  isLoading: false,
};

const DEFAULT_CONTACT_DETAIL: ContactDetailData = {
  contact: null,
  isLoading: false,
};

const AddressBooksContext = createContext<AddressBooksData>(
  DEFAULT_ADDRESS_BOOKS,
);
const ContactDetailContext = createContext<ContactDetailData>(
  DEFAULT_CONTACT_DETAIL,
);

export interface ContactsAppDataProviderProps {
  addressBooks?: AddressBooksData;
  contactDetail?: ContactDetailData;
  children: ReactNode;
}

export function ContactsAppDataProvider({
  addressBooks = DEFAULT_ADDRESS_BOOKS,
  contactDetail = DEFAULT_CONTACT_DETAIL,
  children,
}: ContactsAppDataProviderProps) {
  return createElement(
    AddressBooksContext.Provider,
    { value: addressBooks },
    createElement(
      ContactDetailContext.Provider,
      { value: contactDetail },
      children,
    ),
  );
}

export function useAddressBooks(): AddressBooksData {
  return useContext(AddressBooksContext);
}

export function useContactDetail(): ContactDetailData {
  return useContext(ContactDetailContext);
}

// ---------------------------------------------------------------------------
// Tasks App Data Types & Hooks
// ---------------------------------------------------------------------------

export interface TaskSummaryItem {
  id: number;
  title: string;
  description?: string;
  status: string;
  priority: string;
  due_at?: string | null;
  assignee_email?: string | null;
  scope_type?: string;
}

export interface TaskListsData {
  tasks: TaskSummaryItem[];
  activeStatusFilter?: string;
  activeScopeFilter?: string;
  isLoading: boolean;
  refresh?: () => void;
}

export interface ActiveTaskData {
  task: TaskSummaryItem | null;
  isLoading: boolean;
  selectTask?: (task: TaskSummaryItem | null) => void;
  updateTask?: (id: number, patch: Partial<TaskSummaryItem>) => Promise<void>;
}

const DEFAULT_TASK_LISTS: TaskListsData = {
  tasks: [],
  isLoading: false,
};

const DEFAULT_ACTIVE_TASK: ActiveTaskData = {
  task: null,
  isLoading: false,
};

const TaskListsContext = createContext<TaskListsData>(DEFAULT_TASK_LISTS);
const ActiveTaskContext = createContext<ActiveTaskData>(DEFAULT_ACTIVE_TASK);

export interface TasksAppDataProviderProps {
  taskLists?: TaskListsData;
  activeTask?: ActiveTaskData;
  children: ReactNode;
}

export function TasksAppDataProvider({
  taskLists = DEFAULT_TASK_LISTS,
  activeTask = DEFAULT_ACTIVE_TASK,
  children,
}: TasksAppDataProviderProps) {
  return createElement(
    TaskListsContext.Provider,
    { value: taskLists },
    createElement(ActiveTaskContext.Provider, { value: activeTask }, children),
  );
}

export function useTaskLists(): TaskListsData {
  return useContext(TaskListsContext);
}

export function useActiveTask(): ActiveTaskData {
  return useContext(ActiveTaskContext);
}

// ---------------------------------------------------------------------------
// Notes App Data Types & Hooks
// ---------------------------------------------------------------------------

export interface NoteSpaceSummary {
  id: number;
  name: string;
  visibility: string;
}

export interface NoteSummaryItem {
  id: number;
  space_id: number;
  title: string;
  content_md: string;
  version: number;
  updated_at?: string;
}

export interface NotesListData {
  spaces: NoteSpaceSummary[];
  notes: NoteSummaryItem[];
  activeSpaceId: number | null;
  isLoading: boolean;
  selectNote?: (noteId: number) => void;
  refresh?: () => void;
}

export interface NoteEditorData {
  note: NoteSummaryItem | null;
  title: string;
  content: string;
  isDirty: boolean;
  isSaving: boolean;
  setTitle?: (title: string) => void;
  setContent?: (content: string) => void;
  insertText?: (snippet: string) => void;
  save?: () => Promise<void>;
}

const DEFAULT_NOTES_LIST: NotesListData = {
  spaces: [],
  notes: [],
  activeSpaceId: null,
  isLoading: false,
};

const DEFAULT_NOTE_EDITOR: NoteEditorData = {
  note: null,
  title: "",
  content: "",
  isDirty: false,
  isSaving: false,
};

const NotesListContext = createContext<NotesListData>(DEFAULT_NOTES_LIST);
const NoteEditorContext = createContext<NoteEditorData>(DEFAULT_NOTE_EDITOR);

export interface NotesAppDataProviderProps {
  notesList?: NotesListData;
  noteEditor?: NoteEditorData;
  children: ReactNode;
}

export function NotesAppDataProvider({
  notesList = DEFAULT_NOTES_LIST,
  noteEditor = DEFAULT_NOTE_EDITOR,
  children,
}: NotesAppDataProviderProps) {
  return createElement(
    NotesListContext.Provider,
    { value: notesList },
    createElement(NoteEditorContext.Provider, { value: noteEditor }, children),
  );
}

export function useNotesList(): NotesListData {
  return useContext(NotesListContext);
}

export function useNoteEditor(): NoteEditorData {
  return useContext(NoteEditorContext);
}
