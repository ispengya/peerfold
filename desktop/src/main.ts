import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import "./style.css";

const isWindows = navigator.userAgent.includes("Windows");
const isMac = navigator.userAgent.includes("Macintosh");
const driverName = isWindows ? "WinFsp" : "NFSv4";
const trayLocation = isWindows ? "Windows 系统托盘" : "macOS 菜单栏";

const appIconURL = new URL("../src-tauri/icons/icon.png", import.meta.url).href;

type Role = {
  ID: string;
  Kind: string;
  Label: string;
  Name: string;
  PeerName?: string;
  Server: string;
  Listen: string;
  MountPoint: string;
  Shares: Record<string, string> | null;
  ShareExcludes: Record<string, string[]> | null;
  Running: boolean;
  Paused: boolean;
  Waiting: boolean;
  Indexing: boolean;
  IndexPhase: string;
  IndexEntries: number;
  IndexTotal: number;
  IndexError: string;
	ConnectionPhase: string;
	ConnectionError: string;
};
type Snapshot = {
  Version: string;
  Device: string;
  Home: string;
  DefaultShare: string;
  DefaultMount: string;
  Roles: Role[];
};
type UpdateInfo = {
  Current: string;
  Latest: string;
  Notes: string;
  DownloadURL: string;
  Available: boolean;
  Pending: boolean;
  InApp: boolean;
};
type NetworkClient = {
  Name: string;
  RemoteAddr: string;
  Since: string;
  Aggregate: boolean;
};
type NetworkMount = {
  Name: string;
  RemoteAddr: string;
  Since: string;
  MountPoint: string;
};
type Topology = {
  Local: boolean;
  Address: string;
  ServerName: string;
  Reachable: boolean;
  Error: string;
  CheckedAt: string;
  Clients: NetworkClient[];
  Mounts: NetworkMount[];
};
type Reply = {
  ConnectionCheck: { Address: string; ShareAllowed: boolean; MountAllowed: boolean; MountReason: string } | null;
  LogCleanup: { Files: number; Bytes: number; Skipped: { Path: string; Reason: string }[] } | null;
  Topology: Topology | null;
  OK: boolean;
  Error: string;
  Warnings: string[] | null;
  State: Snapshot | null;
  Invitations: string[] | null;
  DriverReady: boolean | null;
};
type Setup = {
  mode: string;
  name: string;
  connection: string;
  address: string;
  code: string;
  manual: boolean;
  share: boolean;
  mount: boolean;
  shareName: string;
  folder: string;
  excludes: string;
  mountPoint: string;
  listen: string;
  check: Reply["ConnectionCheck"];
  checking: boolean;
  checkError: string;
  checkVersion: number;
};
const app = document.querySelector<HTMLDivElement>("#app")!;
let state: Snapshot | null = null;
let page = "overview";
let busy = false;
let message = "";
let warning = "";
let driver: boolean | null = null;
let updateInfo: UpdateInfo | null = null;
let updateChecking = false;
let updateError = "";
let updateNoticeDismissed = false;
let updateDownloading = false;
let updateReady = false;
let updateInstalling = false;
let updateReceived = 0;
let updateTotal = 0;
let invitations: string[] = [];
let topologies = new Map<string, { role: Role; topology: Topology | null; error: string }>();
let topologyLoading = false;
let topologyRequest = 0;
let topologyChecked = 0;
let refreshing = false;
function topologyRoles() {
  const groups = new Map<string, Role>();
  for (const r of state?.Roles || []) {
    const address = r.Kind === "server" ? r.Listen.replace(/^(0\.0\.0\.0|\[::\]):/, "127.0.0.1:") : r.Server.replace(/^localhost:/, "127.0.0.1:");
    if (!address) continue;
    const previous = groups.get(address);
    if (!previous || r.Kind === "server" || (r.Kind === "mount" && previous.Kind !== "server")) groups.set(address, r);
  }
  return [...groups.values()];
}
let setup: Setup | null = null;
let editingRole: Role | null = null;
let editingMount: { role: Role; point: string } | null = null;
let editingServer: { role: Role; ip: string; port: string } | null = null;
let editingExcludes: { role: Role; name: string; paths: string } | null = null;
const commonExcludes = [
  "node_modules", ".next", ".nuxt", ".vite", ".turbo",
  ".venv", "venv", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
  ".gradle", ".cache",
].map((name) => "**/" + name);
const buildExcludes = ["target", "build", "dist", "coverage", "logs", "tmp"].map((name) => "**/" + name);
function excludeLines(value: string) {
  return [...new Set(value.split(/\r?\n/).map((p) => p.trim()).map((p) => p.length > 1 ? p.replace(/\/$/, "") : p).filter(Boolean))];
}
let modalResolve: ((value: boolean) => void) | null = null;
function node<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  text = "",
  className = "",
): HTMLElementTagNameMap[K] {
  const element = document.createElement(tag);
  element.textContent = text;
  element.className = className;
  return element;
}
function icon(name: string) {
  const paths: Record<string, string> = {
    home: "M3 10 12 3l9 7v10h-6v-7H9v7H3Z",
    folder: "M3 7V4h6l3 3h9v13H3Z",
    drive: "m5 4-3 12v4h20v-4L19 4ZM2 16h20M17 19h2",
    network: "M12 8V3M5 21v-5h14v5M12 16v-4M9 8h6v4H9ZM2 21h6M16 21h6",
    settings:
      "M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8ZM10 2h4l1 3 3 1 3 3-1 3 1 3-3 3-3 1-1 3h-4l-1-3-3-1-3-3 1-3-1-3 3-3 3-1Z",
    arrow: "M5 12h14m-5-5 5 5-5 5",
    plus: "M12 5v14M5 12h14",
    check: "m5 12 4 4L19 6",
    refresh: "M20 8a8 8 0 1 0 0 8M20 3v5h-5",
    copy: "M8 8h12v13H8ZM4 16H2V2h12v2",
    info: "M12 10v7M12 6h.01M22 12a10 10 0 1 0-20 0 10 10 0 0 0 20 0",
  };
  const holder = node("span", "", "svg");
  holder.innerHTML =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="' +
    (paths[name] || paths.info) +
    '"/></svg>';
  return holder;
}
function appIcon() {
  const image = node("img", "", "app-icon");
  image.src = appIconURL;
  image.alt = "Peerfold";
  return image;
}
function button(label: string, action: () => void, style = "", glyph = "") {
  const b = node("button", label, style);
  b.disabled = busy;
  b.onclick = action;
  if (glyph) b.prepend(icon(glyph));
  return b;
}
function actions(...buttons: HTMLElement[]) {
  const row = node("div", "", "actions");
  row.append(...buttons);
  return row;
}
function dot(active: boolean) {
  return node("span", "", "status-dot" + (active ? " green" : ""));
}
function status(r: Role) {
	if (r.ConnectionPhase === "reconnecting") return "连接中断 · 正在重试";
	if (r.ConnectionPhase === "failed" && !r.Paused) return "连接已断开";
  if (r.Indexing) return "正在建立索引";
  if (r.IndexError) return "索引失败";
  return r.Waiting
    ? "等待服务端连接"
    : r.Running
      ? r.Kind === "mount"
        ? "已挂载"
        : "运行中"
      : r.Paused
        ? "已暂停"
        : "已停止";
}
function roleOnline(r: Role) {
  return r.Running && !r.Waiting && !r.Indexing && r.ConnectionPhase !== "failed" && r.ConnectionPhase !== "reconnecting";
}
function textGroup(title: string, detail: string) {
  const group = node("div", "", "grow");
  group.append(node("h2", title), node("p", detail));
  return group;
}
function heading(title: string, subtitle: string, control?: HTMLElement) {
  const h = node("header");
  const group = node("div");
  group.append(node("h1", title), node("p", subtitle));
  h.append(group);
  if (control) h.append(control);
  return h;
}
function panel(
  title: string,
  detail: string,
  glyph: string,
  control?: HTMLElement,
) {
  const card = node("section", "", "panel");
  const top = node("div", "", "panel-heading");
  const mark = node("div", "", "feature-icon");
  mark.append(icon(glyph));
  top.append(mark, textGroup(title, detail));
  if (control) top.append(control);
  card.append(top);
  return card;
}
async function request(
  data: Record<string, unknown>,
  quiet = false,
): Promise<Reply> {
  const reply = await invoke<Reply>("backend", { request: data });
  if (reply.State) state = reply.State;
  if (!reply.OK) throw new Error(reply.Error || "操作未完成");
  if (!quiet && reply.Warnings?.length) warning = reply.Warnings.join("\n");
  return reply;
}
async function act(work: () => Promise<void>) {
  if (busy) return;
  busy = true;
  message = "";
  warning = "";
  render();
  try {
    await work();
  } catch (err) {
    warning = err instanceof Error ? err.message : String(err);
  } finally {
    busy = false;
    render();
  }
}
function confirmAction(
  title: string,
  detail: string,
  label = "确认",
  destructive = false,
): Promise<boolean> {
  const host = document.querySelector("#modal")!;
  const backdrop = node("div", "", "backdrop");
  const box = node("section", "", "modal");
  box.role = "alertdialog";
  box.setAttribute("aria-modal", "true");
  const end = (yes: boolean) => {
    host.replaceChildren();
    modalResolve?.(yes);
    modalResolve = null;
  };
  const cancel = button("取消", () => end(false));
  cancel.disabled = false;
  const yes = button(
    label,
    () => end(true),
    destructive ? "danger" : "primary",
  );
  yes.disabled = false;
  box.append(
    icon("info"),
    node("h2", title),
    node("p", detail),
    actions(cancel, yes),
  );
  backdrop.append(box);
  host.append(backdrop);
  cancel.focus();
  return new Promise((resolve) => (modalResolve = resolve));
}
function changePage(next: string) {
  if (busy) return;
  page = next;
  if (next === "network" && topologyRoles().length)
    void refreshTopology(false);
  setup = null;
  editingRole = null;
  editingMount = null;
  editingServer = null;
  editingExcludes = null;
  message = "";
  warning = "";
  render();
}
function startSetup(mode = "join", mountOnly = false) {
  editingRole = null;
  editingMount = null;
  editingServer = null;
  setup = {
    mode,
    name: state?.Device || "我的电脑",
    connection: "",
    address: mode === "join" ? "" : state?.Roles[0]?.Server || "",
    code: "",
    manual: false,
    share: mode === "create" || mode === "add" ? !mountOnly : false,
    mount: mode === "create" || mode === "add" ? mountOnly : false,
    shareName: "工作资料",
    folder: "",
    excludes: commonExcludes.join("\n"),
    mountPoint: state?.DefaultMount || "",
    listen: "0.0.0.0:7000",
    check: null,
    checking: false,
    checkError: "",
    checkVersion: 0,
  };
  const mountCount = state?.Roles.filter((r) => r.Kind === "mount").length || 0;
  if (mountCount) setup.mountPoint += " " + (mountCount + 1);
  page = "setup";
  render();
}
let connectionTimer: ReturnType<typeof setTimeout> | undefined;
function connectionChanged(s: Setup) {
  s.check = null;
  s.checkError = "";
  s.checking = true;
  s.share = false;
  s.mount = false;
  s.checkVersion++;
  // Disable immediately without replacing the input while the user types.
  document.querySelectorAll<HTMLInputElement>('.feature-choices input').forEach((field) => { field.checked = false; field.disabled = true; });
  clearTimeout(connectionTimer);
  connectionTimer = setTimeout(() => void verifyConnection(s), 650);
}
async function verifyConnection(s: Setup) {
  if (setup !== s) return;
  const version = s.checkVersion;
  s.checking = true;
  render();
  try {
    const reply = await invoke<Reply>("backend", { request: { Action: "check_connection", Connection: s.manual ? "" : s.connection, Address: s.address, Code: s.code } });
    if (setup !== s || version !== s.checkVersion) return;
    if (!reply.OK || !reply.ConnectionCheck) throw new Error(reply.Error || "连接验证失败");
    s.check = reply.ConnectionCheck;
    s.address = s.check.Address;
    s.checkError = "";
  } catch (err) {
    if (setup !== s || version !== s.checkVersion) return;
    s.check = null;
    s.checkError = String(err instanceof Error ? err.message : err);
  } finally {
    if (setup === s && version === s.checkVersion) { s.checking = false; render(); }
  }
}
function addShare() {
  const clients = state?.Roles.filter((r) => r.Kind === "client") || [];
  if (clients.length > 1) {
    changePage("choose-share-network");
    return;
  }
  addShareFor(clients[0]);
}
function addShareFor(client?: Role) {
  startSetup("add");
  editingRole = client || null;
  render();
}
async function toggleRole(r: Role) {
  const action = r.Running ? "stop" : "start";
  if (
    (action === "start" && r.Paused) ||
    (action === "stop" && r.Kind === "server")
  ) {
    const yes = await confirmAction(
      action === "start" ? "恢复" + r.Label + "？" : "停止服务端？",
      action === "start"
        ? "使用已保存的设置重新检查并启动。"
        : "整个网络将断开连接，其他电脑需要等待服务端恢复。",
      action === "start" ? "确认恢复" : "停止服务端",
      action === "stop",
    );
    if (!yes) return;
  }
  await act(async () => {
    await request({ Action: action, ID: r.ID, Confirm: true });
    message = action === "start" ? "功能已启动。" : "功能已暂停。";
  });
}
async function remountDrive(r: Role) {
  if (!(await confirmAction("重新挂载磁盘？", "请先保存并关闭磁盘中的文件。磁盘将短暂卸载，再连接同一个网络以重新载入内容。", "重新挂载", false))) return;
  await act(async () => {
    await request({ Action: "stop", ID: r.ID });
    await request({ Action: "start", ID: r.ID, Confirm: true });
    message = "磁盘已重新挂载。";
  });
}
function editMountPoint(r: Role) {
  editingMount = { role: r, point: r.MountPoint };
  page = "mount";
  message = "";
  warning = "";
  render();
}
async function saveMountPoint() {
  const edit = editingMount!;
  if (!(await confirmAction(
    "修改挂载根目录？",
    "新位置：" + edit.point + "。" +
      (edit.role.Running
        ? "请先保存并关闭磁盘中的文件，磁盘将卸载并在新位置重新挂载。"
        : "保存后，下次恢复挂载将使用这个位置。"),
    edit.role.Running ? "保存并重新挂载" : "保存位置",
  ))) return;
  await act(async () => {
    await request({ Action: "mount_point", ID: edit.role.ID, MountPoint: edit.point, Confirm: true });
    editingMount = null;
    page = "overview";
    message = edit.role.Running ? "挂载根目录已更新，磁盘已重新挂载。" : "挂载根目录已保存。";
  });
}
function roleControl(r: Role) {
  if (r.Kind === "client") {
    if (!Object.keys(r.Shares || {}).length)
      return button("添加共享文件夹", () => addShareFor(r));
    return button(r.Indexing ? "停止建立索引" : r.Waiting ? "停止连接" : r.Running ? "暂停全部共享" : "开启全部共享", () => void toggleRole(r));
  }
  return button(
    r.Running
      ? r.Kind === "mount" ? "卸载磁盘" : "暂停服务端"
      : r.Kind === "mount" ? "恢复挂载" : "恢复服务端",
    () => void toggleRole(r),
  );
}
function shareDetail(r: Role) {
  if (r.IndexError) return "建立索引失败：" + r.IndexError + "。可重试启动共享，详细原因见本机日志。";
  if (r.Indexing) {
    if (r.IndexPhase === "counting") return "正在统计需要建立索引的条目，已发现 " + (r.IndexEntries || 0).toLocaleString() + " 个。排除目录不计入统计，可以继续使用程序或停止索引。";
    const phase = r.IndexPhase === "watching" ? "正在准备目录监听" : r.IndexPhase === "reconciling" ? "正在核对目录变化" : "正在扫描并发布目录";
    const count = (r.IndexEntries || 0).toLocaleString() + (r.IndexPhase !== "reconciling" && r.IndexTotal ? " / " + r.IndexTotal.toLocaleString() : "");
    return phase + "，已处理 " + count + " 个条目。目录变化时总数可能调整，核对完成后才会显示共享中。";
  }
  if (!Object.keys(r.Shares || {}).length) return "尚未添加共享文件夹";
  if (r.Waiting) return "正在等待服务端连接，文件夹暂未对外共享。";
  return r.Running
    ? "全部文件夹正在共享。暂停会停用整组共享；移除仅从列表中移除所选文件夹。"
    : "全部共享已暂停。下方是已保存的文件夹，恢复后会一起共享。";
}
function indexingProgress(r: Role) {
  const progress = node("progress");
  progress.setAttribute("aria-label", "共享索引进度");
  progress.style.width = "100%";
  progress.max = 100;
  if (r.IndexTotal > 0 && (r.IndexPhase === "watching" || r.IndexPhase === "scanning")) {
    const part = Math.min(1, r.IndexEntries / r.IndexTotal);
    progress.value = Math.min(99, part * 100);
  }
  return progress;
}

function sidebar() {
  const aside = node("aside");
  const brand = node("div", "", "brand");
  const mark = node("div", "", "brand-mark");
  mark.append(appIcon());
  brand.append(mark, node("strong", "Peerfold"));
  aside.append(brand);
  const nav = node("nav");
  for (const [id, glyph, label] of [
    ["overview", "home", "概览"],
    ["mounts", "drive", "网络挂载"],
    ["shares", "folder", "共享文件夹"],
    ["network", "network", "网络连接"],
  ])
    nav.append(
      button(
        label,
        () => changePage(id),
        "nav-item" + (page === id ? " selected" : ""),
        glyph,
      ),
    );
  aside.append(nav);
  const bottom = node("div", "", "sidebar-bottom");
  bottom.append(
    button(
      "设置与维护",
      () => changePage("settings"),
      "nav-item" + (page === "settings" ? " selected" : ""),
      "settings",
    ),
    node("div", isWindows ? "Windows 桌面版" : "Mac 桌面版", "version"),
  );
  aside.append(bottom);
  return aside;
}
function welcome() {
  const content = node("div", "", "welcome");
  const symbol = node("div", "", "welcome-symbol");
  symbol.append(appIcon());
  content.append(
    symbol,
    node("h1", "连接电脑，访问共享文件。"),
    node("p", "共享本机文件夹，或把网络共享挂载到这台电脑。"),
  );
  const choices = node("div", "", "choices");
  for (const [mode, glyph, title, detail] of [
    [
      "create",
      "network",
      "创建新网络",
      "这台电脑作为服务端，使用期间保持在线",
    ],
    ["join", "folder", "加入已有网络", "粘贴一次连接信息，开始共享或访问文件"],
  ]) {
    const b = button("", () => startSetup(mode), "choice");
    const mark = node("div", "", "choice-icon");
    mark.append(icon(glyph));
    b.append(mark, node("strong", title), node("span", detail), icon("arrow"));
    choices.append(b);
  }
  const note = node("div", "", "welcome-note");
  note.append(
    icon("check"),
    node("span", "主程序已包含，无需安装 Go"),
    node("span", isMac ? "使用系统自带的 NFSv4" : "挂载时再检查 WinFsp", "muted"),
  );
  content.append(choices, note);
  return content;
}
function folderRow(r: Role, name: string, path: string, removable = false) {
  const row = node("div", "", "folder-row");
  const glyph = node("div", "", "folder-glyph");
  glyph.append(icon("folder"));
  const text = node("div", "", "grow");
  text.append(node("strong", name), node("span", path, "path"));
  const rules = r.ShareExcludes?.[name] || [];
  text.append(node("span", rules.length ? "已设置 " + rules.length + " 条自定义排除规则" : "未设置自定义排除规则", "folder-state"));
  row.append(
    glyph,
    text,
    button(
      removable ? "打开" : isWindows ? "在资源管理器中打开" : "在 Finder 中显示",
      () =>
        void act(async () => {
          await invoke("open_folder", { id: r.ID, share: name });
        }),
    ),
  );
  row.append(button("排除设置", () => editExcludes(r, name)));
  if (removable) {
    text.append(node("span", r.Indexing ? "正在建立索引" : r.IndexError ? "索引失败" : r.Waiting ? "等待连接" : r.Running ? "正在共享" : "共享已暂停", "folder-state"));
    row.append(button("移除共享文件夹", () => void removeShare(r, name)));
  }
  return row;
}
function editExcludes(r: Role, name: string) {
  editingExcludes = { role: r, name, paths: (r.ShareExcludes?.[name] || []).join("\n") };
  page = "excludes";
  message = "";
  warning = "";
  render();
}
function excludeEditor(value: string, update: (value: string) => void, root: () => string) {
  const section = node("div", "", "exclude-editor");
  const label = node("label", "排除规则 · 每行一个");
  const field = node("textarea");
  field.value = value;
  field.rows = 9;
  field.spellcheck = false;
  field.disabled = busy;
  field.placeholder = "**/node_modules\n**/*.log\nfrontend/dist";
  const count = node("span", "", "exclude-count");
  const updateCount = () => { count.textContent = "共 " + excludeLines(field.value).length + " 个路径"; };
  const setValue = (next: string) => {
    field.value = next;
    update(next);
    updateCount();
  };
  field.oninput = () => { update(field.value); updateCount(); };
  updateCount();
  label.append(field);
  const tools = actions(
    button("选择排除文件夹…", () => {
      if (!root().trim()) { warning = "请先选择共享文件夹，再选择要排除的子目录。"; render(); return; }
      void invoke<string[]>("choose_excluded_folders", { root: root() }).then((selected) => {
        if (selected.length) setValue([...new Set([...excludeLines(field.value), ...selected])].join("\n"));
      }).catch((err) => { warning = String(err); render(); });
    }),
    button("补充常见目录", () => setValue([...new Set([...excludeLines(field.value), ...commonExcludes])].join("\n"))),
    button("补充构建和日志目录", () => setValue([...new Set([...excludeLines(field.value), ...buildExcludes])].join("\n"))),
    button("清空", () => setValue(""), "text-button"),
    count,
  );
  section.append(
    node("p", "规则相对于共享文件夹：* 匹配一层名称，? 匹配一个字符，** 跨任意层级。匹配目录时排除整个子树。", "exclude-help"),
    node("p", "例如 **/node_modules 排除所有层级的依赖目录；*.log 只匹配根目录，**/*.log 匹配所有层级；frontend/dist 只排除指定路径。不支持 ! 反向规则。", "exclude-help"),
    label, tools,
    node("p", "默认排除依赖和缓存。清空规则后仍会隐藏 .git。", "small-copy"),
  );
  return section;
}
function excludesPage(main: HTMLElement) {
  const edit = editingExcludes!;
  main.append(heading("排除设置", "选择“" + edit.name + "”中不需要共享的内容。", button("返回共享文件夹", () => changePage("shares"))));
  const card = panel(edit.name, edit.role.Shares?.[edit.name] || "", "folder");
  card.classList.add("setup-panel");
  card.append(
    node("div", "排除的内容保留在本机，不扫描、不监听，也不显示在挂载目录中。", "info-box"),
    excludeEditor(edit.paths, (v) => { edit.paths = v; }, () => edit.role.Shares?.[edit.name] || ""),
    node("p", edit.role.Running ? "修改规则会短暂重启这组共享。请先在各挂载设备保存并关闭这组共享中的文件，重启后重新打开。" : "保存后保持当前暂停状态，下次启动共享时生效。", "small-copy"),
  );
  const end = actions(
    button("取消", () => changePage("shares")),
    button("保存排除设置", () => void saveExcludes(), "primary"),
  );
  end.classList.add("right");
  card.append(end);
  main.append(card);
}
async function saveExcludes() {
  const edit = editingExcludes!;
  await act(async () => {
    const rules = excludeLines(edit.paths);
    await request({ Action: "share_excludes", ID: edit.role.ID, ExpectedShares: edit.role.Shares, ExpectedRules: edit.role.ShareExcludes?.[edit.name] || [], ShareExcludes: { [edit.name]: rules } });
    editingExcludes = null;
    page = "shares";
    message = "“" + edit.name + "”的排除设置已保存。";
  });
}
async function removeShare(r: Role, name: string) {
  if (
    !(await confirmAction(
      "移除共享文件夹“" + name + "”？",
      "本地文件保留。重新添加此目录会恢复已保存的排除规则。" +
        (r.Running ? "这组共享会中断，请先在各挂载设备保存并关闭文件。" : "") +
        (Object.keys(r.Shares || {}).length === 1 ? "这是最后一个文件夹，移除后整组共享将保持暂停。" : ""),
      "移除共享文件夹",
      true,
    ))
  )
    return;
  const shares = { ...r.Shares };
  delete shares[name];
  await act(async () => {
    await request({ Action: "shares", ID: r.ID, ExpectedShares: r.Shares, Shares: shares });
    message = "共享列表已更新。";
  });
}
function overview(main: HTMLElement) {
  if (!state?.Roles.length) {
    main.append(welcome());
    return;
  }
  const drives = state.Roles.filter((r) => r.Kind === "mount");
  const server = state.Roles.find((r) => r.Kind === "server");
  const clients = state.Roles.filter((r) => r.Kind === "client");
  main.append(
    heading(
      "概览",
      "这台电脑· " + state.Device,
      button(
        "刷新",
        () =>
          void act(async () => {
            await request({ Action: "status" });
            message = "状态已更新。";
          }),
        "",
        "refresh",
      ),
    ),
  );
  const online = state.Roles.filter(roleOnline).length;
  const issues = state.Roles.filter(r => r.Waiting || r.IndexError || r.ConnectionPhase === "failed" || r.ConnectionPhase === "reconnecting" || (!r.Running && !r.Paused));
  const hero = node("section", "", "dashboard-hero");
  const heroText = node("div");
  heroText.append(node("span", "WORKSPACE STATUS", "eyebrow"), node("h2", issues.length ? "有连接需要关注" : online ? "你的工作空间已连接" : "工作空间已就绪"), node("p", issues.length ? issues.length + " 项连接异常，已保留你的配置。" : online ? online + " 项功能正在运行，文件通过网络直接访问。" : "启动共享或挂载，继续访问你的文件。"));
  hero.append(heroText, button("查看网络", () => changePage("network"), "hero-action", "arrow"));
  main.append(hero);
  const metrics = node("div", "", "dashboard-metrics");
  for (const [title, value, detail, glyph, destination] of [
    ["网络磁盘", String(drives.length), drives.filter(roleOnline).length + " 个已连接", "drive", "mounts"],
    ["共享文件夹", String(clients.reduce((n,r) => n + Object.keys(r.Shares || {}).length, 0)), clients.filter(roleOnline).length + " 个共享连接在线", "folder", "shares"],
    ["已保存网络", String(topologyRoles().length), server?.Running ? "本机服务端运行中" : "按需连接，独立管理", "network", "network"],
  ]) {
    const metric = button("", () => changePage(destination), "dashboard-metric");
    const label = node("div", "", "metric-label"); label.append(icon(glyph), node("span", title));
    const number = node("div", "", "metric-number"); number.append(node("strong", value), node("span", detail));
    metric.append(label, number); metrics.append(metric);
  }
  main.append(metrics);
  const lower = node("div", "", "dashboard-columns");
  const connections = node("section", "", "dashboard-section");
  const title = node("div", "", "section-title"); title.append(node("h2", "连接概况"), button("全部拓扑", () => changePage("network"), "text-button", "arrow")); connections.append(title);
  for (const target of topologyRoles()) {
    const members = state.Roles.filter(r => r.ID === target.ID || (r.Server && r.Server === (target.Kind === "server" ? target.Listen.replace(/^0\.0\.0\.0:/,"127.0.0.1:") : target.Server)));
    const active = members.some(roleOnline), waiting = members.some(r => r.Waiting);
    const row = node("div", "", "connection-summary");
    const mark = node("div", "", "connection-mark"); mark.append(icon("network"));
    const text = node("div", "", "grow"); text.append(node("strong", target.Kind === "server" ? "本机网络" : "远端网络"), node("span", target.Kind === "server" ? target.Listen : target.Server));
    row.append(mark, text, node("span", waiting ? "重连中" : active ? "已连接" : "未连接", "state-pill" + (active ? " online" : ""))); connections.append(row);
  }
  const activity = node("section", "", "dashboard-section");
  activity.append(node("div", "", "section-title")); activity.firstElementChild!.append(node("h2", "运行状态"));
  if (issues.length) for (const r of issues) {
    const row = node("div", "", "activity-item"); row.append(dot(false), node("div", r.Label + " · " + status(r))); activity.append(row);
  } else {
    const empty = node("div", "", "dashboard-calm"); empty.append(icon("check"), node("strong", online ? "运行正常" : "当前没有进行中的任务"), node("p", "配置已保存，可从左侧启动共享和网络磁盘。")); activity.append(empty);
  }
  const background = node("p", "关闭窗口后，已启动的功能继续在后台运行。", "dashboard-note");
  lower.append(connections, activity); main.append(lower, background);
}
function connectionSettings(r: Role) {
  const details = node("details", "", "connection-settings");
  details.append(node("summary", "连接设置"), connectionCard(r));
  return details;
}
function mountsPage(main: HTMLElement) {
  main.append(heading("网络挂载", "把网络中的共享文件夹作为磁盘访问。", button("添加网络磁盘", () => startSetup("join", true), "primary", "plus")));
  const drives = state?.Roles.filter(r => r.Kind === "mount") || [];
  if (!drives.length) main.append(panel("还没有网络磁盘", "使用服务端提供的连接信息添加挂载。", "drive"));
  for (const drive of drives) {
    const controls = actions(button("修改位置", () => editMountPoint(drive)));
    if (roleOnline(drive)) controls.append(button("重新挂载", () => void remountDrive(drive)), button("打开磁盘", () => void act(async () => { await invoke("open_folder", {id:drive.ID,share:null}); }), "primary"));
    controls.append(roleControl(drive));
    const card = panel(drive.Server, status(drive) + (isMac ? " · NFSv4 · " : " · ") + drive.MountPoint, "drive", controls);
    if (drive.ConnectionPhase === "reconnecting") card.append(node("p", "服务端连接已中断，正在有限重试。磁盘入口暂时保留，期间读写会报告失败；重试耗尽后自动卸载。", "inline-tip"));
    if (drive.ConnectionError && !drive.Paused) card.append(node("p", drive.ConnectionError, "inline-tip"));
    card.append(connectionSettings(drive));
    main.append(card);
  }
}
function sharesPage(main: HTMLElement) {
  main.append(
    heading(
      "共享文件夹",
      "选择你希望其他电脑访问的目录。",
      button("添加文件夹", addShare, "primary", "plus"),
    ),
  );
  const clients = state?.Roles.filter((r) => r.Kind === "client") || [];
  if (!clients.length) {
    main.append(
      panel(
        "还没有共享文件夹",
        "文件保留在这台电脑，网络中的可信设备可以读写。",
        "folder",
        button("选择文件夹", addShare, "primary"),
      ),
    );
    return;
  }
  for (const r of clients) {
    const card = panel(r.Name, r.Server + " · " + status(r) + " · " + Object.keys(r.Shares || {}).length + " 个文件夹", "folder", actions(button("添加文件夹", () => addShareFor(r)), roleControl(r)));
    card.append(node("p", shareDetail(r), "body-copy"));
    if (r.Indexing) card.append(indexingProgress(r));
    if (r.ConnectionError && !r.Paused) card.append(node("p", r.ConnectionError, "inline-tip"));
    card.append(connectionSettings(r));
    for (const [name, path] of Object.entries(r.Shares || {}))
      card.append(folderRow(r, name, path, true));
    main.append(card);
  }
}
function input(
  label: string,
  value: string,
  onInput: (value: string) => void,
  placeholder = "",
  password = false,
) {
  const group = node("label", label);
  const field = node("input");
  field.value = value;
  field.placeholder = placeholder;
  field.type = password ? "password" : "text";
  field.autocomplete = "off";
  field.spellcheck = false;
  field.oninput = () => onInput(field.value);
  group.append(field);
  return group;
}
function mountPointInput(value: string, onInput: (value: string) => void) {
  const row = node("div", "", "input-action");
  row.append(
    input("挂载根目录", value, onInput, "输入完整路径，或选择空文件夹"),
    button("选择文件夹", () => {
      void invoke<string | null>("choose_folder")
        .then((folder) => {
          if (folder) {
            onInput(folder);
            render();
          }
        })
        .catch((err) => {
          warning = String(err);
          render();
        });
    }),
  );
  return row;
}
function mountPointPage(main: HTMLElement) {
  const edit = editingMount!;
  edit.role = state?.Roles.find((role) => role.ID === edit.role.ID) || edit.role;
  main.append(heading("修改挂载根目录", "设置这台电脑上网络磁盘的入口。", button("取消", () => changePage("overview"))));
  const card = node("section", "", "panel setup-panel");
  card.append(
    node("h3", "网络磁盘"),
    node("p", "当前位置：" + edit.role.MountPoint, "body-copy"),
    mountPointInput(edit.point, (value) => (edit.point = value)),
    node("p", "请选择空文件夹，也可以输入尚不存在的完整目录路径，挂载时会自动创建。", "small-copy"),
    node("p", edit.role.Running ? "保存后会卸载磁盘并在新位置重新挂载，请先保存并关闭磁盘中的文件。" : "保存位置后保持当前停止状态，可在概览中恢复挂载。", "body-copy"),
  );
  const end = actions(
    button("取消", () => changePage("overview")),
    button(edit.role.Running ? "保存并重新挂载" : "保存位置", () => void saveMountPoint(), "primary"),
  );
  end.classList.add("right");
  card.append(end);
  main.append(card);
}
function editServerListen(role: Role) {
  const split = role.Listen.lastIndexOf(":");
  editingServer = {
    role,
    ip: remoteHost(role.Listen),
    port: role.Listen.slice(split + 1),
  };
  page = "server";
  message = "";
  warning = "";
  render();
}
async function saveServerListen() {
  const edit = editingServer!;
  const ip = edit.ip.trim().replace(/^\[|\]$/g, "");
  const port = edit.port.trim();
  if (!ip || !/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535) {
    warning = "请输入监听 IP，以及 1–65535 之间的端口。";
    render();
    return;
  }
  const address = (ip.includes(":") ? "[" + ip + "]" : ip) + ":" + port;
  if (!(await confirmAction(
    "修改服务端 IP 和端口？",
    "新监听地址：" + address + "。运行中的服务端及使用它的本机共享、挂载会短暂重启，请先保存并关闭磁盘中的文件。已暂停的功能保持暂停。其他电脑需更新连接地址。",
    "确认保存",
  ))) return;
  await act(async () => {
    await request({ Action: "server_listen", ID: edit.role.ID, Listen: address, Confirm: true });
    invitations = [];
    topologies.clear();
    topologyRequest++;
    topologyLoading = false;
    editingServer = null;
    page = "overview";
    message = "服务端地址已更新，本机连接已同步。请向其他电脑提供新的连接信息。";
  });
}
function serverListenPage(main: HTMLElement) {
  const edit = editingServer!;
  main.append(heading("修改服务端 IP 和端口", "设置这台电脑接受网络连接的地址。", button("取消", () => changePage("overview"))));
  const card = node("section", "", "panel setup-panel");
  const portInput = input("端口", edit.port, value => edit.port = value, "7001");
  const field = portInput.querySelector("input")!;
  field.type = "number";
  field.min = "1";
  field.max = "65535";
  card.append(
    node("p", "当前监听地址：" + edit.role.Listen, "body-copy"),
    input("监听 IP", edit.ip, value => edit.ip = value, "0.0.0.0"),
    portInput,
    node("p", "0.0.0.0 表示监听所有 IPv4 网卡，也可填写这台电脑的局域网 IP 或 IPv6 地址。", "small-copy"),
    node("p", "保存时会检查地址和端口。运行中的本机功能会短暂重启，已暂停的功能保持暂停；其他电脑需要更新连接地址。", "body-copy"),
    actions(button("取消", () => changePage("overview")), button("保存 IP 和端口", () => void saveServerListen(), "primary")),
  );
  main.append(card);
}
function networkPage(main: HTMLElement) {
  const server = state?.Roles.find((r) => r.Kind === "server");
  main.append(
    heading(
      "网络连接",
      "管理本机创建的网络，也可以加入其他服务端。",
      actions(
        ...(!server ? [button("创建本机网络", () => startSetup("create"))] : []),
        button("加入其他网络", () => startSetup("join"), "primary", "plus"),
      ),
    ),
  );
  const card = panel(
    server ? "本机创建的网络" : "当前网络",
    server
      ? "监听地址 · " + server.Listen
      : state?.Roles[0]?.Server || "尚未配置",
    "network",
    server ? button("修改 IP 和端口", () => editServerListen(server)) : undefined,
  );
  if (server) {
    card.append(
      node("p", "完整连接信息包含登记凭据，请只分享给可信设备。", "body-copy"),
      button(
        invitations.length ? "隐藏完整连接信息" : "显示完整连接信息",
        () => {
          if (invitations.length) {
            invitations = [];
            render();
            return;
          }
          void act(async () => {
            invitations =
              (await request({ Action: "invite" })).Invitations || [];
          });
        },
        "primary",
      ),
    );
    invitations.forEach((text) => {
      const row = node("div", "", "invite");
      row.append(
        node("code", text),
        button(
          "复制",
          () => {
            void invoke("copy_connection", { text })
              .then(() => {
                message = "连接信息已复制。";
                render();
              })
              .catch(() => {
                warning = "请手动选择并复制连接信息。";
                render();
              });
          },
          "",
          "copy",
        ),
      );
      card.append(row);
    });
  }
  if (server) main.append(card);
  if (server) card.querySelector(".panel-heading")?.append(roleControl(server));
  if (topologyRoles().length) main.append(topologyPanel());
  else main.append(panel("尚未配置网络", "添加共享或网络磁盘后，这里会显示全部网络拓扑。", "network"));
}
function connectionCard(r: Role) {
  const card = panel(r.Kind === "client" ? "共享连接 · " + r.Name : "挂载连接", r.Server + " · " + status(r), "network", roleControl(r));
  let connection = "";
  card.append(
    node("p", "只修改此连接，其他网络保持原设置。更新前请先停止此连接。", "body-copy"),
    input("完整连接信息", "", (value) => connection = value, "peerfold://join?..."),
    actions(button("更新此连接", () => void act(async () => {
      await request({ Action: "connection", ID: r.ID, Connection: connection });
      message = "该连接已更新。";
    }))),
  );
  return card;
}
function chooseShareNetworkPage(main: HTMLElement) {
  main.append(heading("选择共享所属网络", "选择要添加文件夹的共享连接。", button("返回", () => changePage("shares"))));
  for (const r of state?.Roles.filter((role) => role.Kind === "client") || [])
    main.append(panel(r.Name, r.Server + " · " + status(r), "network", button("添加到此网络", () => addShareFor(r))));
  main.append(actions(button("加入其他网络", () => startSetup("join"))));
}
function remoteHost(address: string): string {
  if (address.startsWith("[")) return address.slice(1, address.indexOf("]"));
  const split = address.lastIndexOf(":");
  return split > -1 ? address.slice(0, split) : address;
}
function connectedAt(value: string): string {
  const time = new Date(value);
  return Number.isFinite(time.getTime()) && time.getFullYear() > 1970
    ? "接入于 " +
        time.toLocaleString("zh-CN", {
          month: "numeric",
          day: "numeric",
          hour: "2-digit",
          minute: "2-digit",
        })
    : "连接时间未知";
}
function topologyNode(
  name: string,
  detail: string,
  glyph: string,
  online: boolean,
  extra?: string,
) {
  const card = node("div", "", "topology-node");
  const top = node("div", "", "topology-node-top");
  const mark = node("div", "", "topology-icon");
  mark.append(icon(glyph));
  const text = node("div", "", "grow");
  text.append(node("strong", name), node("span", detail, "topology-detail"));
  top.append(mark, text, dot(online));
  card.append(top);
  if (extra) card.append(node("span", extra, "topology-extra"));
  return card;
}
function topologyPanel(): HTMLElement {
  const refreshButton = button(topologyLoading ? "刷新中…" : "刷新拓扑", () => void refreshTopology(), "", "refresh");
  refreshButton.disabled = busy || topologyLoading;
  const card = node("section", "", "unified-topology");
  const title = node("div", "", "section-title");
  const intro = node("div"); intro.append(node("h2", "网络拓扑"), node("p", "全部网络与设备，在一张图中查看连接关系。"));
  title.append(intro, refreshButton); card.append(title);
  const targets = topologyRoles();
  const viewport = node("div", "", "topology-viewport");
  const canvas = node("div", "", "topology-canvas"); canvas.setAttribute("role", "img"); canvas.setAttribute("aria-label", "所有网络和设备的统一拓扑图");
  type GraphNode = { id:string; name:string; detail:string; glyph:string; online:boolean; x:number; y:number; phase?:string; kind?:string };
  const nodes:GraphNode[] = [], edges:{from:string;to:string;label:string;online:boolean}[] = [];
  const normalized = (address:string) => address.replace(/^(0\.0\.0\.0|\[::\]|localhost):/,"127.0.0.1:");
  let cursor = 54;
  for (const target of targets) {
    const entry = topologies.get(target.ID), topology = entry?.topology;
    const reachable = !!topology?.Reachable;
    const address = normalized(target.Kind === "server" ? target.Listen : target.Server);
    const saved = (state?.Roles || []).filter(r => r.ID === target.ID || (r.Server && normalized(r.Server) === address));
    const known = saved.filter(r => r.Kind === "client" || r.Kind === "mount");
    const clients = reachable ? topology.Clients : [];
    const mounts = reachable ? topology.Mounts : [];
    const peerName = (r:Role) => r.PeerName || r.Name || state?.Device || "";
    const matchedClients = new Set<string>(), matchedMounts = new Set<string>();
    const peers = known.map(r => {
      const name = peerName(r);
      const observed = r.Kind === "client" ? clients.find(p => p.Name === name) : mounts.find(p => p.Name === name && p.MountPoint === r.MountPoint);
      if (observed) (r.Kind === "client" ? matchedClients : matchedMounts).add(r.Kind === "client" ? observed.Name : observed.Name + "\n" + r.MountPoint);
      const online = reachable && !!observed;
      const phase = r.Paused ? "已暂停" : r.ConnectionPhase === "reconnecting" ? "重连中" : online ? r.Indexing ? "建立索引中" : "在线" : reachable ? "未连接" : "连接待确认";
      return { name:(r.Kind === "client" ? "共享端 · " : "挂载端 · ") + (r.Name || name || "本机"), detail:r.Kind === "mount" ? r.MountPoint : Object.keys(r.Shares || {}).join("、") || "尚无共享目录", glyph:r.Kind === "client" ? "folder" : "drive", type:r.Kind === "client" ? "共享" : "挂载", kind:r.Kind, online, phase, local:true };
    });
    peers.push(...clients.filter(p => !matchedClients.has(p.Name)).map(p => ({name:"共享端 · " + p.Name,detail:remoteHost(p.RemoteAddr),glyph:"folder",type:"共享",kind:"client",online:true,phase:"在线",local:false})),
      ...mounts.filter(p => !matchedMounts.has(p.Name + "\n" + p.MountPoint)).map(p => ({name:"挂载端 · " + p.Name,detail:p.MountPoint || remoteHost(p.RemoteAddr),glyph:"drive",type:"挂载",kind:"mount",online:true,phase:"在线",local:false})));
    const leftPeers = peers.filter(p => p.kind === "mount");
    const rightPeers = peers.filter(p => p.kind === "client");
    const span = Math.max(130, Math.max(leftPeers.length, rightPeers.length) * 104), center = cursor + span / 2 - 38;
    const serverID = "server:" + target.ID;
    nodes.push({id:serverID,name:target.Kind === "server" ? "本机服务端" : "远端服务端",detail:target.Kind === "server" ? target.Listen : target.Server,glyph:"network",online:reachable,x:326,y:center,kind:"server",phase:reachable ? "在线" : topologyLoading && !entry ? "查询中" : "离线"});
    for (const group of [leftPeers, rightPeers]) group.forEach((peer,i) => {
      const left = peer.kind === "mount";
      const id = serverID + ":" + peer.kind + ":" + i;
      const y = cursor + (span - group.length * 104) / 2 + i * 104;
      nodes.push({id,name:peer.name,detail:(peer.local ? "本机 · " : "") + peer.detail,glyph:peer.glyph,online:peer.online,phase:peer.phase,kind:peer.kind,x:left ? 22 : 654,y});
      edges.push({from:left ? id : serverID,to:left ? serverID : id,label:peer.type,online:peer.online});
    });
    cursor += span + 48;
  }
  const height = Math.max(350,cursor + 10);
  const columns = node("div", "", "graph-columns");
  columns.append(node("span", "挂载端"), node("span", "服务端"), node("span", "共享端 / Client"));
  canvas.append(columns);
  canvas.style.width="910px";canvas.style.height=height+"px";
  canvas.style.setProperty("zoom", String(Math.min(1, Math.max(.5, (window.innerWidth - 334) / 910))));
  const svg = document.createElementNS("http://www.w3.org/2000/svg","svg");
  svg.setAttribute("width","910");svg.setAttribute("height",String(height));svg.classList.add("graph-lines");svg.setAttribute("aria-hidden","true");
  for (const edge of edges) {
    const from=nodes.find(n=>n.id===edge.from)!,to=nodes.find(n=>n.id===edge.to)!;
    const x1=from.x+232,y1=from.y+38,x2=to.x,y2=to.y+38,mid=(x1+x2)/2;
    const path=document.createElementNS(svg.namespaceURI,"path");path.setAttribute("d",'M '+x1+' '+y1+' C '+mid+' '+y1+', '+mid+' '+y2+', '+x2+' '+y2);path.setAttribute("class",edge.online?"graph-edge online":"graph-edge");svg.append(path);
    const text=document.createElementNS(svg.namespaceURI,"text");text.setAttribute("x",String(mid));text.setAttribute("y",String((y1+y2)/2-9));text.setAttribute("text-anchor","middle");text.textContent=edge.label;svg.append(text);
  }
  canvas.append(svg);
  for (const item of nodes) {
    const el=node("div","","graph-device"+(!item.online?" offline-device":""));
    if (item.kind) el.dataset.roleKind = item.kind;
    el.style.left=item.x+"px";el.style.top=item.y+"px";
    const mark=node("div","","graph-device-icon");mark.append(icon(item.glyph));
    const text=node("div","","grow");const name=node("strong",item.name);name.title=item.name;const detail=node("span",item.detail);detail.title=item.detail;text.append(name,detail);
    el.append(mark,text,dot(item.online));if(item.phase)el.append(node("small",item.phase,"graph-phase"));canvas.append(el);
  }
  viewport.append(canvas);card.append(viewport);
  const legend=node("div","","graph-legend");legend.append(node("span","实线 · 已连接"),node("span","虚线 · 已配置，当前未连接"),node("span","设备身份按当前网络登记信息展示"));card.append(legend);
  const errors=targets.filter(r=>topologies.get(r.ID)?.error || topologies.get(r.ID)?.topology?.Error);
  if(errors.length){const details=node("details","","graph-diagnostics");details.append(node("summary",errors.length+" 个网络暂时无法查询 · 查看详情"));for(const r of errors)details.append(node("p",(r.Server||r.Listen)+"："+(topologies.get(r.ID)?.error||topologies.get(r.ID)?.topology?.Error)));card.append(details);}
  return card;
}
function renderTopology() {
  if (page !== "network" || busy || modalResolve) return;
  const previous = document.querySelector<HTMLElement>(".unified-topology");
  if (!previous) return;
  const viewport = previous.querySelector<HTMLElement>(".topology-viewport");
  const left = viewport?.scrollLeft || 0, top = viewport?.scrollTop || 0;
  const diagnosticsOpen = previous.querySelector<HTMLDetailsElement>(".graph-diagnostics")?.open;
  const updated = topologyPanel(); previous.replaceWith(updated);
  const next = updated.querySelector<HTMLElement>(".topology-viewport");
  if (next) { next.scrollLeft = left; next.scrollTop = top; }
  const details = updated.querySelector<HTMLDetailsElement>(".graph-diagnostics");
  if (details) details.open = !!diagnosticsOpen;
}
async function refreshTopology(manual = true) {
  const targets = topologyRoles();
  if (topologyLoading || busy || !targets.length) return;
  // Role polling also runs during indexing/reconnection. It must not trigger
  // another network scan every two seconds or whenever this page is revisited.
  if (!manual && Date.now() - topologyChecked < 15000) return;
  topologyChecked = Date.now();
  topologyLoading = true;
  const currentRequest = ++topologyRequest;
  renderTopology();
  let cursor = 0;
  const worker = async () => {
    while (cursor < targets.length && currentRequest === topologyRequest) {
      const target = targets[cursor++];
      try {
        const reply = await invoke<Reply>("backend", {request:{Action:"topology",ID:target.ID}});
        if (currentRequest === topologyRequest) topologies.set(target.ID, {role:target,topology:reply.Topology,error:reply.OK ? "" : reply.Error});
      } catch (err) {
        if (currentRequest === topologyRequest) topologies.set(target.ID, {role:target,topology:null,error:String(err)});
      }
      if (currentRequest === topologyRequest) renderTopology();
    }
  };
  try { await Promise.all(Array.from({length:Math.min(4,targets.length)},worker)); }
  finally {
    if (currentRequest === topologyRequest) { topologyLoading = false; renderTopology(); }
  }
}
async function maintenance(action: string) {
  if (
    action !== "doctor" &&
    !(await confirmAction(
      action === "clean" ? "清空本机日志内容？" : "重置本机全部角色设置？",
      action === "clean"
        ? "将清空服务端、共享和挂载的历史日志。后台功能继续运行，并继续记录新日志。设置、凭据和共享文件保留。"
        : "请先停止全部功能。角色配置和凭据会被删除，需要重新登记。共享文件保留。",
      action === "clean" ? "清理日志" : "重置设置",
      action === "reset",
    ))
  )
    return;
  await act(async () => {
    if (action === "clean") {
      const result = (await request({ Action: "clean_logs", Confirm: true })).LogCleanup;
      if (!result) throw new Error("未收到日志清理结果，请重试。");
      const skipped = result.Skipped || [];
      message = result.Files > 0
        ? "已清理 " + result.Files + " 个日志文件，释放约 " + formatBytes(result.Bytes) + "。后台功能继续运行，后续会写入新日志。"
        : skipped.length ? "本次没有清理日志，请查看未清理原因。" : "没有需要清理的历史日志。";
      if (skipped.length)
        warning = skipped.length + " 个日志文件未清理：\n" + skipped.map(item => item.Path + "：" + item.Reason).join("\n");
    } else {
      message = await invoke<string>("maintenance", { action });
      await request({ Action: "status" }, true);
    }
  });
}
function formatBytes(bytes: number) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + " KB";
  return (bytes / (1024 * 1024)).toFixed(1) + " MB";
}
async function checkUpdate(manual = false) {
  if (updateChecking || updateDownloading || updateInstalling || updateReady) return;
  updateChecking = true;
  updateError = "";
  if (manual) render();
  try {
    updateInfo = await invoke<UpdateInfo>("check_update");
    if (manual) updateNoticeDismissed = false;
  } catch (err) {
    if (manual) updateError = String(err);
  } finally {
    updateChecking = false;
    // Background completion must not replace a form or an open confirmation.
    if (!busy && !modalResolve && page !== "setup" && page !== "excludes" &&
        !(document.activeElement instanceof HTMLInputElement) &&
        !(document.activeElement instanceof HTMLTextAreaElement)) render();
  }
}
async function installUpdate() {
  if (!updateReady || busy || updateInstalling) return;
  if (!(await confirmAction("安装更新并重启？", "请先保存并关闭网络磁盘中的文件。程序会正常停止挂载、共享和服务端，完全退出后自动安装新版并重新打开。配置和共享文件保留；停止失败会取消安装。", "安装并重启"))) return;
  updateInstalling = true;
  await act(async () => {
    try { await invoke("install_update", { confirm: true }); }
    catch (err) { updateInstalling = false; throw err; }
  });
}
async function downloadUpdate() {
  if (updateDownloading || updateReady || !updateInfo?.InApp) return;
  updateDownloading = true; updateError = ""; updateReceived = 0; updateTotal = 0;
  render();
  try {
    await invoke("download_update", { version: updateInfo.Latest });
    updateReady = true;
  } catch (err) { updateError = String(err); }
  finally { updateDownloading = false; if (!busy && !modalResolve) render(); }
  // Do not interrupt another form or confirmation if the user navigated away.
  if (updateReady && page === "settings" && !busy && !modalResolve) await installUpdate();
}
function updatePanel() {
  const card = panel("软件更新", "当前版本：" + (updateInfo?.Current || state?.Version || "读取中…"), "info");
  const check = button(updateChecking ? "正在检查…" : "检查更新", () => void checkUpdate(true));
  check.disabled = busy || updateChecking || updateDownloading || updateReady || updateInstalling;
  card.append(actions(check));
  if (updateError) card.append(node("p", updateError, "body-copy"));
  else if (updateInfo && !updateChecking) {
    card.append(node("p", updateInfo.Available ? "发现新版本 v" + updateInfo.Latest
      : updateInfo.Pending ? "发现新版本 v" + updateInfo.Latest + "，本平台安装包尚未就绪，请稍后重新检查。"
      : "当前已是最新版本，无需更新。", "body-copy"));
    if (updateInfo.Available) {
      if (updateReady) {
        card.append(node("p", updateInstalling ? "正在停止后台功能并安装更新，请稍候…" : "下载完成，签名验证通过，可随时安装。", "body-copy"));
        const install = button("安装并重启", () => void installUpdate(), "primary");
        install.disabled = busy || updateInstalling;
        card.append(actions(install));
      } else if (updateDownloading) {
        const progress = node("progress");
        if (updateTotal > 0) { progress.max = updateTotal; progress.value = updateReceived; }
        card.append(progress, node("p", "正在下载更新：" + formatBytes(updateReceived) + (updateTotal ? " / " + formatBytes(updateTotal) : "") + "，完成后将验证签名。", "body-copy"));
      } else if (updateInfo.InApp) {
        card.append(actions(button("下载更新 v" + updateInfo.Latest, () => void downloadUpdate(), "primary")));
      } else {
        card.append(node("p", "此版本的应用内更新包尚未就绪，请稍后重新检查。", "body-copy"));
      }
      const details = node("details");
      details.append(node("summary", "更新说明"));
      const notes = node("p", updateInfo.Notes || "此版本暂无更新说明。", "small-copy");
      notes.style.whiteSpace = "pre-wrap";
      details.append(notes);
      card.append(details, node("p", "下载期间可继续使用。下载和签名验证完成后，可选择“安装并重启”或稍后安装。", "inline-tip"));
    }
  }
  card.append(node("p", "每次打开应用后台检查一次正式版本，也可手动检查。", "small-copy"));
  return card;
}
function settingsPage(main: HTMLElement) {
  main.append(heading("设置与维护", "本机环境、后台运行和数据管理。"));
  main.append(updatePanel());
  const environment = panel(
    "运行环境",
    "主程序已包含，无需 Go 或编译器。",
    "check",
    button(
      "检查 " + driverName + " 挂载环境",
      () =>
        void act(async () => {
          driver = (await request({ Action: "driver" })).DriverReady;
        }),
    ),
  );
  if (driver !== null)
    environment.append(
      node(
        "div",
        driverName + (driver ? " 挂载环境已就绪" : " 挂载环境尚未就绪"),
        "environment-result",
      ),
    );
  environment.append(
    node(
      "div",
      isWindows
        ? "挂载网络磁盘需要 WinFsp。安装后点击检查挂载环境即可重试；创建服务端与共享文件夹无需驱动。"
        : "使用 macOS 自带的 NFSv4 工具挂载，无需安装驱动或启用扩展。检查仅确认本机系统工具可用。",
      "inline-tip",
    ),
  );
  if (isWindows) environment.append(actions(button("WinFsp 官方安装说明", () => void invoke("open_help", { topic: "driver" }))));
  main.append(environment);
  const hideGit = node("button", "", "toggle on");
  hideGit.type = "button";
  hideGit.disabled = true;
  hideGit.setAttribute("role", "switch");
  hideGit.setAttribute("aria-label", "隐藏 .git");
  hideGit.setAttribute("aria-checked", "true");
  hideGit.setAttribute("aria-describedby", "hide-git-note");
  hideGit.append(node("span"));
  const git = panel("隐藏 .git", "已开启 · 当前版本暂不支持关闭", "folder", hideGit);
  const note = node("p", "为避免跨平台 Git 扫描导致卡顿，所有共享文件夹都会隐藏 .git 目录和同名文件。你可以在挂载端编辑代码，请在共享端使用 Git。", "inline-tip");
  note.id = "hide-git-note";
  git.append(note);
  main.append(git);
  const tools = panel(
    "日志与设置",
    "清理日志无需停止本机功能；重置设置前需停止全部功能。共享文件始终保留。",
    "settings",
  );
  tools.append(
    actions(
      button("检查环境", () => void maintenance("doctor")),
      button("清理日志", () => void maintenance("clean")),
      button("重置设置", () => void maintenance("reset")),
    ),
  );
  main.append(tools);
  const exit = panel(
    "关闭与移除",
    "关闭窗口后可从" + trayLocation + "查看本机功能，逐项停止或停止全部并退出。",
    "info",
  );
  exit.append(
    actions(
      button("关闭窗口，后台继续运行", () => void invoke("hide_window")),
      button("停止全部并退出", () => void stopAndQuit()),
      button(
        "移除应用说明",
        () =>
          void confirmAction(
            "移除 Peerfold",
            isWindows ? "先使用“停止全部并退出”，然后在 Windows 设置 → 应用 → 已安装的应用中卸载 Peerfold。设置、凭据、日志和共享文件保留。" : "先使用“停止全部并退出”，然后将 Peerfold.app 移到废纸篓。设置、凭据、日志和共享文件保留。",
            "知道了",
          ),
      ),
    ),
  );
  main.append(
    exit,
    node(
      "p",
      "Peerfold " +
        (state?.Version || "") +
        " · Tauri + 系统 WebView · Go 核心",
      "small-copy",
    ),
  );
}
async function stopAndQuit() {
  if (
    await confirmAction(
      "停止全部功能并退出？",
      "磁盘将卸载，共享会暂停。本机服务端停止后整个网络将断开。",
      "停止并退出",
      true,
    )
  )
    await act(async () => {
      await request({ Action: "stop_all", Confirm: true });
      await invoke("quit_app");
    });
}
function setupPage(main: HTMLElement) {
  const s = setup!;
  main.append(
    heading(
      editingRole
        ? "添加共享文件夹"
        : s.mode === "add"
          ? "添加本机功能"
          : "设置这台电脑",
      "确认连接与目录后，保存并启动。",
      button("取消", () => changePage("overview")),
    ),
  );
  const card = node("section", "", "panel setup-panel");
  if (!editingRole && s.mode !== "add" && !state?.Roles.length) {
    const segment = node("div", "", "segmented");
    for (const [mode, label] of [
      ["create", "创建新网络"],
      ["join", "加入已有网络"],
    ])
      segment.append(
        button(
          label,
          () => {
            s.mode = mode;
            render();
          },
          s.mode === mode ? "active" : "",
        ),
      );
    card.append(segment);
  }
  if (!editingRole && s.mode === "create") {
    card.append(
      node(
        "div",
        "以下选择均包含服务端。使用这个网络期间，请保持这台电脑在线。",
        "info-box",
      ),
      input("监听地址", s.listen, (v) => (s.listen = v)),
    );
  } else if (
    !editingRole &&
    !(s.mode === "add" && state?.Roles.some((r) => r.Kind === "server"))
  ) {
    card.append(
      input(
        "完整连接信息",
        s.connection,
        (v) => { s.connection = v; connectionChanged(s); },
        "粘贴 peerfold://join?...",
      ),
      button(
        s.manual ? "收起单独填写" : "分别填写地址和登录码",
        () => {
          s.manual = !s.manual;
          connectionChanged(s);
          render();
        },
        "text-button",
      ),
    );
    if (s.manual) {
      const row = node("div", "", "two-fields");
      row.append(
        input(
          "服务端地址",
          s.address,
          (v) => { s.address = v; connectionChanged(s); },
          "192.168.1.20:7000",
        ),
        input("登录码", s.code, (v) => { s.code = v; connectionChanged(s); }, "PF1.…", true),
      );
      card.append(row);
    }
    const verify = button(s.checking ? "正在验证…" : "验证连接", () => { clearTimeout(connectionTimer); void verifyConnection(s); });
    verify.disabled = busy || s.checking;
    card.append(actions(verify));
    card.append(node("p", s.checking ? "正在验证服务端和挂载名额…" : s.checkError || (s.check ? "连接验证通过 · " + s.check.Address + "。" + (s.check.MountAllowed ? "可开启共享或挂载。" : s.check.MountReason) : "粘贴连接信息后先验证，再选择共享或挂载。"), s.checkError ? "body-copy" : "small-copy"));
  }
  if (!editingRole) {
    card.append(input("电脑名称", s.name, (v) => (s.name = v)));
    if (s.mode === "join" && state?.Roles.length)
      card.append(node("p", "此连接单独保存，已有网络保持原设置。电脑名称重复时会自动添加编号。", "small-copy"));
    const options = node("div", "", "feature-choices");
    for (const [key, label] of [
      ["share", "共享本机文件夹"],
      ["mount", "挂载网络磁盘"],
    ] as const) {
      const group = node("label");
      const check = node("input");
      check.type = "checkbox";
      check.checked = s[key];
      const needsCheck = s.mode !== "create" && !(s.mode === "add" && state?.Roles.some((r) => r.Kind === "server"));
      if (needsCheck && (!s.check || s.checking || !(key === "mount" ? s.check.MountAllowed : s.check.ShareAllowed))) {
        check.disabled = true;
        check.checked = false;
        group.title = s.check?.MountReason || "请先验证服务端连接";
      }
      check.onchange = () => {
        s[key] = check.checked;
        render();
      };
      group.append(check, node("span", label));
      options.append(group);
    }
    card.append(options);
    card.append(node("p", "同一台电脑可以挂载多个服务端，每个服务端同时只有一个挂载端；各挂载连接使用独立目录。", "small-copy"));
    if (!s.share && !s.mount)
      card.append(
        node(
          "p",
          s.mode === "create" ? "仅运行服务端。" : "请至少选择一个功能。",
          "small-copy",
        ),
      );
  }
  if (s.share || editingRole) {
    const section = node("div", "", "form-section");
    section.append(
      node("h3", "共享文件夹"),
      input("共享名称", s.shareName, (v) => (s.shareName = v)),
    );
    const path = input(
      "本机目录",
      s.folder,
      (v) => (s.folder = v),
      "选择要共享的文件夹",
    );
    const row = node("div", "", "input-action");
    row.append(
      path,
      button("选择文件夹", () => {
        void invoke<string | null>("choose_folder")
          .then((folder) => {
            if (folder) {
              s.folder = folder;
              s.shareName =
                folder.split(/[\\/]/).filter(Boolean).pop() || "工作资料";
              render();
            }
          })
          .catch((err) => {
            warning = String(err);
            render();
          });
      }),
    );
    section.append(
      row,
      node(
        "p",
        "网络中的可信设备可以读写这个目录，文件保留在本机。",
        "small-copy",
      ),
    );
    const exclusions = node("details", "", "exclude-details");
    const summary = node("summary");
    const updateSummary = () => { summary.textContent = "排除内容 · " + excludeLines(s.excludes).length + " 个路径，可修改"; };
    updateSummary();
    exclusions.append(summary, excludeEditor(s.excludes, (v) => { s.excludes = v; updateSummary(); }, () => s.folder));
    section.append(exclusions);
    card.append(section);
  }
  if (s.mount && !editingRole) {
    const section = node("div", "", "form-section");
    section.append(
      node("h3", "网络磁盘"),
      mountPointInput(s.mountPoint, (v) => (s.mountPoint = v)),
      node(
        "p",
        "请选择空文件夹，或输入挂载时自动创建的新目录。每个网络同时允许一台电脑挂载。" +
          (isMac ? "本机使用 NFSv4，暂不支持扩展属性和新建以 ._ 开头的文件。" : "缺少驱动时，共享功能可以继续运行。"),
        "small-copy",
      ),
    );
    card.append(section);
  }
  const end = actions(
    button("取消", () => changePage("overview")),
    button(editingRole ? "保存共享文件夹" : "保存并启动", () => void saveSetup(), "primary"),
  );
  end.classList.add("right");
  card.append(end);
  main.append(card);
}
async function saveSetup() {
  const s = setup!;
  const needsCheck = !editingRole && s.mode !== "create" && !(s.mode === "add" && state?.Roles.some((r) => r.Kind === "server"));
  if (needsCheck && (!s.check || s.checking)) { warning = "请先验证连接，再选择共享或挂载。"; render(); return; }
  if (editingRole && Object.hasOwn(editingRole.Shares || {}, s.shareName)) {
    warning = "这个共享名称已存在，请使用其他名称。";
    render();
    return;
  }
  if (
    !(await confirmAction(
      editingRole ? "保存共享文件夹？" : "保存并启动这些功能？",
      (s.share ? "共享目录：" + s.folder + "。" : "") +
        (s.mount ? "磁盘位置：" + s.mountPoint + "。" : "") +
        (s.mode === "create" ? "这台电脑将运行服务端。" : "") +
        (editingRole ? "重新添加曾共享的目录会合并原有排除规则。" : "") +
        (editingRole?.Running ? "这组共享会短暂重启，请先在各挂载设备保存并关闭文件。" : "") +
        (editingRole && !editingRole.Running ? "全部共享保持暂停，可稍后手动恢复。" : "网络内可信设备可以读写共享目录。"),
      editingRole ? "保存共享文件夹" : "保存并启动",
    ))
  )
    return;
  await act(async () => {
    if (editingRole)
      await request({
        Action: "shares",
        ID: editingRole.ID,
        ExpectedShares: editingRole.Shares || {},
        Shares: { ...editingRole.Shares, [s.shareName]: s.folder },
        ShareExcludes: { [s.shareName]: excludeLines(s.excludes) },
      });
    else
      await request({
        Action: "configure",
        Mode: s.mode,
        Connection: s.manual ? "" : s.connection,
        Address: s.address,
        Code: s.code,
        Name: s.name,
        Listen: s.listen,
        Share: s.share,
        Mount: s.mount,
        Shares: s.share ? { [s.shareName]: s.folder } : {},
        ShareExcludes: s.share ? { [s.shareName]: excludeLines(s.excludes) } : {},
        MountPoint: s.mountPoint,
      });
    setup = null;
    editingRole = null;
    page = "overview";
    message = "设置已保存。";
  });
}
function render() {
  app.replaceChildren(sidebar());
  const main = node("main");
  if ((updateInfo?.Available || updateReady) && !updateNoticeDismissed && page !== "settings") {
    const notice = node("div", "", "notice");
    notice.append(icon("info"), node("span", updateReady ? "更新已准备好，可安装并重启" : "发现新版本 v" + updateInfo?.Latest, "grow"),
      button("查看更新", () => changePage("settings")),
      button("稍后", () => { updateNoticeDismissed = true; render(); }));
    main.append(notice);
  }
  if (warning) {
    const notice = node("div", "", "notice warning");
    notice.append(icon("info"));
    const body = node("div", "", "grow");
    body.append(node("strong", "需要你处理"), node("p", warning));
    if (isWindows && (warning.includes("WinFsp") || warning.includes("驱动"))) {
      body.append(actions(button("WinFsp 安装说明", () => void invoke("open_help", { topic: "driver" }))));
    }
    notice.append(
      body,
      button(
        "×",
        () => {
          warning = "";
          render();
        },
        "icon-button",
      ),
    );
    main.append(notice);
  }
  if (message) {
    const notice = node("div", "", "notice success");
    notice.append(icon("check"), node("span", message));
    main.append(notice);
  }
  if (page === "setup" && setup) setupPage(main);
  else if (page === "mount" && editingMount) mountPointPage(main);
  else if (page === "server" && editingServer) serverListenPage(main);
  else if (page === "mounts") mountsPage(main);
  else if (page === "shares") sharesPage(main);
  else if (page === "choose-share-network") chooseShareNetworkPage(main);
  else if (page === "excludes" && editingExcludes) excludesPage(main);
  else if (page === "network") networkPage(main);
  else if (page === "settings") settingsPage(main);
  else overview(main);
  const footer = node("footer");
  footer.append(
    node("span", busy ? "正在处理，请稍候…" : "关闭窗口后，后台功能继续运行"),
    node("span", busy ? "处理中" : "本机模式", "footer-status"),
  );
  main.append(footer);
  app.append(main, node("div", "", "modal-host"));
  app.lastElementChild!.id = "modal";
}
async function refresh() {
  if (updateInstalling || refreshing) return;
  refreshing = true;
  try {
    const previous = JSON.stringify(state);
    await request({ Action: "status" }, true);
    if (page === "network") void refreshTopology(false);
    if (
      previous !== JSON.stringify(state) &&
      page !== "setup" &&
      page !== "excludes" &&
      !busy &&
      !modalResolve &&
      !(document.activeElement instanceof HTMLInputElement)
    )
      render();
  } catch (err) {
    warning = String(err);
    render();
  } finally { refreshing = false; }
}
document.addEventListener("keydown", (event) => {
  if (event.key === "Escape" && modalResolve) {
    document.querySelector("#modal")!.replaceChildren();
    modalResolve(false);
    modalResolve = null;
  }
});
void listen("roles-changed", () => {
  if (!busy && !modalResolve) void refresh();
});
void listen<{ received: number; total: number | null }>("update-progress", (event) => {
  updateReceived = event.payload.received; updateTotal = event.payload.total || 0;
  if (page === "settings" && updateDownloading && !busy && !modalResolve) render();
});
document.addEventListener("visibilitychange", () => {
  if (!document.hidden && !busy && !modalResolve) void refresh();
});
setInterval(() => {
  if (!document.hidden && !busy && !modalResolve && page !== "setup")
    void refresh();
}, 15000);
setInterval(() => {
  if (!document.hidden && !busy && !modalResolve && page !== "setup" && state?.Roles.some((r) => r.Indexing || r.Waiting || r.ConnectionPhase === "reconnecting"))
    void refresh();
}, 2000);
render();
void (async () => {
  try {
    await request({ Action: "status" }, true);
    render();
  } catch (err) {
    warning = String(err);
    render();
  }
})();
void checkUpdate();
