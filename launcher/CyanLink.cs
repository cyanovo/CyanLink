using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Globalization;
using System.IO;
using System.Net;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;
using Microsoft.Win32;

namespace CyanLink
{
    static class Program
    {
        [STAThread]
        static void Main(string[] args)
        {
            bool minimized = false;
            foreach (string a in args)
            {
                if (a == "--minimized") minimized = true;
            }
            bool created;
            using (EventWaitHandle show = new EventWaitHandle(false, EventResetMode.AutoReset, "CyanLink.ShowWindow"))
            using (Mutex mutex = new Mutex(true, "CyanLink.Launcher.SingleInstance", out created))
            {
                if (!created)
                {
                    if (!minimized) show.Set();
                    return;
                }
                Application.EnableVisualStyles();
                Application.SetCompatibleTextRenderingDefault(false);
                using (MainForm form = new MainForm(minimized))
                using (System.Windows.Forms.Timer activation = new System.Windows.Forms.Timer())
                {
                    activation.Interval = 200;
                    activation.Tick += delegate { if (show.WaitOne(0)) form.ShowFromTray(); };
                    activation.Start();
                    DesktopLog.Write("客户端启动 " + ReleaseInfo.Version);
                    try { Application.Run(form); } finally { DesktopLog.Write("客户端退出"); }
                }
            }
        }
    }

    class ApiException : Exception
    {
        public ApiException(string msg) : base(msg) { }
    }

    // 与本地核心进程通信（127.0.0.1 + 令牌）。
    static class CoreApi
    {
        public const int Port = 37901;
        public static string Token = "";
        public static string ServerID = "default";
        static readonly JavaScriptSerializer Json = new JavaScriptSerializer();

        public static string DataDir()
        {
            string env = Environment.GetEnvironmentVariable("CYANLINK_DATA_DIR");
            if (!string.IsNullOrEmpty(env)) return env;
            return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "CyanLink");
        }

        public static string TokenPath()
        {
            return Path.Combine(DataDir(), "local_token");
        }

        public static bool LoadToken()
        {
            try
            {
                if (!File.Exists(TokenPath())) return false;
                Token = File.ReadAllText(TokenPath()).Trim();
                return Token.Length >= 16;
            }
            catch { return false; }
        }

        public static Dictionary<string, object> Call(string method, string path, object body)
        {
            // 启动器可能比核心先起来：令牌没读到、或读到旧令牌（核心刚重建）时自动重试一次。
            for (int attempt = 0; attempt < 3; attempt++)
            {
                if (Token.Length == 0) LoadToken();
                try
                {
                    return CallOnce(method, path, body);
                }
                catch (ApiException ae)
                {
                    if (attempt < 2 && ae.Message.IndexOf("本地令牌") >= 0)
                    {
                        System.Threading.Thread.Sleep(300);
                        LoadToken();
                        continue;
                    }
                    throw;
                }
            }
            throw new ApiException("核心还在启动，请稍后再试");
        }

        static Dictionary<string, object> CallOnce(string method, string path, object body)
        {
            string url = "http://127.0.0.1:" + Port.ToString(CultureInfo.InvariantCulture) + path;
            HttpWebRequest req = (HttpWebRequest)WebRequest.Create(url);
            req.Method = method;
            req.Timeout = (path == "/prepare" || path == "/servers/add" || path == "/uninstall") ? 255000 : 15000;
            req.Headers["X-CyanLink-Server"] = ServerID;
            req.ReadWriteTimeout = req.Timeout;
            req.Proxy = null;
            req.Headers["X-Local-Token"] = Token;
            if (body != null)
            {
                byte[] data = Encoding.UTF8.GetBytes(Json.Serialize(body));
                req.ContentType = "application/json; charset=utf-8";
                req.ContentLength = data.Length;
                using (Stream s = req.GetRequestStream())
                {
                    s.Write(data, 0, data.Length);
                }
            }
            try
            {
                using (HttpWebResponse resp = (HttpWebResponse)req.GetResponse())
                using (StreamReader sr = new StreamReader(resp.GetResponseStream(), Encoding.UTF8))
                {
                    return Unwrap(sr.ReadToEnd());
                }
            }
            catch (WebException we)
            {
                HttpWebResponse resp = we.Response as HttpWebResponse;
                if (resp != null)
                {
                    try
                    {
                        using (resp)
                        using (StreamReader sr = new StreamReader(resp.GetResponseStream(), Encoding.UTF8))
                        {
                            Unwrap(sr.ReadToEnd());
                        }
                    }
                    catch (ApiException ae)
                    {
                        throw ae;
                    }
                }
                throw new ApiException("核心未响应，请稍后重试");
            }
        }

        static Dictionary<string, object> Unwrap(string json)
        {
            Dictionary<string, object> env;
            try { env = Json.Deserialize<Dictionary<string, object>>(json); }
            catch { throw new ApiException("核心返回格式异常"); }
            object okObj;
            bool ok = env.TryGetValue("ok", out okObj) && okObj is bool && (bool)okObj;
            if (!ok)
            {
                string err = "请求失败";
                object e;
                if (env.TryGetValue("error", out e) && e != null) err = e.ToString();
                throw new ApiException(err);
            }
            object d;
            if (env.TryGetValue("data", out d) && d is Dictionary<string, object>)
                return (Dictionary<string, object>)d;
            return new Dictionary<string, object>();
        }
    }

    // JSON 取值小工具（JavaScriptSerializer 返回 Dictionary/object[]/int 等）
    static class J
    {
        public static string S(Dictionary<string, object> d, string k)
        {
            object v;
            if (d != null && d.TryGetValue(k, out v) && v != null) return v.ToString();
            return "";
        }
        public static bool B(Dictionary<string, object> d, string k)
        {
            object v;
            return d != null && d.TryGetValue(k, out v) && v is bool && (bool)v;
        }
        public static int I(Dictionary<string, object> d, string k)
        {
            object v;
            if (d == null || !d.TryGetValue(k, out v) || v == null) return 0;
            try { return Convert.ToInt32(v, CultureInfo.InvariantCulture); }
            catch { return 0; }
        }
        public static long L(Dictionary<string, object> d, string k)
        {
            object v;
            if (d == null || !d.TryGetValue(k, out v) || v == null) return 0;
            try { return Convert.ToInt64(v, CultureInfo.InvariantCulture); }
            catch { return 0; }
        }
        public static object[] Arr(Dictionary<string, object> d, string k)
        {
            object v;
            if (d != null && d.TryGetValue(k, out v) && v != null)
            {
                object[] a = v as object[];
                if (a != null) return a;
                // JavaScriptSerializer 把 JSON 数组反序列化成 ArrayList（不是 object[]）
                System.Collections.IList list = v as System.Collections.IList;
                if (list != null)
                {
                    object[] copy = new object[list.Count];
                    list.CopyTo(copy, 0);
                    return copy;
                }
            }
            return new object[0];
        }
        public static Dictionary<string, object> Obj(Dictionary<string, object> d, string k)
        {
            object v;
            if (d != null && d.TryGetValue(k, out v)) return v as Dictionary<string, object>;
            return null;
        }
    }

    // 统一 DPI 缩放：字体由系统按点值放大，这里把 96dpi 设计稿的像素坐标同步放大。
    static class Ui
    {
        public static float F = 1f;

        public static int S(int v) { return (int)Math.Round(v * F); }
        public static Padding SP(Padding p) { return new Padding(S(p.Left), S(p.Top), S(p.Right), S(p.Bottom)); }

        public static void ScaleTree(Control root)
        {
            if (Math.Abs(F - 1f) < 0.01f) return;
            root.SuspendLayout();
            foreach (Control c in root.Controls)
            {
                Label lab = c as Label;
                if (lab != null && lab.AutoSize)
                {
                    c.Location = new Point(S(c.Left), S(c.Top));
                }
                else
                {
                    c.Bounds = new Rectangle(S(c.Left), S(c.Top), S(c.Width), S(c.Height));
                }
                c.Padding = SP(c.Padding);
                c.Margin = SP(c.Margin);
                TableLayoutPanel tlp = c as TableLayoutPanel;
                if (tlp != null)
                {
                    foreach (RowStyle rs in tlp.RowStyles)
                        if (rs.SizeType == SizeType.Absolute) rs.Height *= F;
                    foreach (ColumnStyle cs in tlp.ColumnStyles)
                        if (cs.SizeType == SizeType.Absolute) cs.Width *= F;
                }
                ScaleTree(c);
            }
            root.ResumeLayout(false);
            root.PerformLayout();
        }

        public static void ScaleForm(Form f, int designWidth, int designHeight)
        {
            if (Math.Abs(F - 1f) < 0.01f) return;
            f.ClientSize = new Size(S(designWidth), S(designHeight));
            f.MinimumSize = new Size(S(designWidth * 5 / 6), S(designHeight * 4 / 5));
            ScaleTree(f);
        }
    }

    class MainForm : Form
    {
        // 配色
        static readonly Color BG = Appearance.Canvas;
        static readonly Color SURFACE = Color.White;
        static readonly Color INK = Appearance.Ink;
        static readonly Color MUTED = Appearance.Secondary;
        static readonly Color ACCENT = Appearance.Teal;
        static readonly Color ACCENT2 = Color.FromArgb(8, 145, 178);
        static readonly Color LINE = Color.FromArgb(226, 232, 240);
        static readonly Color GREEN = Color.FromArgb(21, 128, 61);
        static readonly Color RED = Color.FromArgb(185, 28, 28);
        static readonly Color AMBER = Color.FromArgb(180, 83, 9);
        static readonly Color SOFT = Appearance.Tint;

        Panel header, body, loginPage, mainPage;
        Label headerStatus, headerAccount, statusValue, accountValue, serverValue, rangeValue;
        Panel loginCard, loginFormPanel, loginWaitPanel;
        Label loginError, waitCode, waitHint;
        Button loginBtn, reopenBtn;
        Label tunnelEmpty;
        FlowLayoutPanel tunnelFlow;
        TextBox logBox;
        System.Windows.Forms.Timer pollTimer;
        NotifyIcon tray;
        ContextMenuStrip trayMenu;
        Process coreProc;
        DateTime lastCoreTry = DateTime.MinValue;
        bool coreStartFailed = false;
        bool exiting = false;
        bool balloonShown = false;
        bool minimizedStart = false;
        string lastVerifyUrl = "";
        string lastTunnelSig = "";
        int rangeLo = 9000, rangeHi = 9999;
        Font monoFont, boldFont, bigFont;
        Dictionary<string, object> lastState;

        public MainForm(bool minimized)
        {
            minimizedStart = minimized;
            monoFont = new Font("Consolas", 9F);
            boldFont = new Font("Microsoft YaHei UI", 10.5F, FontStyle.Bold);
            bigFont = new Font("Microsoft YaHei UI", 15F, FontStyle.Bold);

            Text = "CyanLink " + ReleaseInfo.Version + " · 青链内网穿透";
            ClientSize = new Size(700, 680);
            MinimumSize = new Size(580, 600);
            StartPosition = FormStartPosition.CenterScreen;
            BackColor = BG;
            Font = new Font("Microsoft YaHei UI", 9F);
            DoubleBuffered = true;
            AutoScaleMode = AutoScaleMode.None;
            Icon = Appearance.BrandIcon(32);

            BuildHeader();
            BuildBody();
            BuildTray();

            pollTimer = new System.Windows.Forms.Timer();
            pollTimer.Interval = 1500;
            pollTimer.Tick += delegate { Poll(); };
            pollTimer.Start();

            Load += delegate
            {
                try
                {
                    using (Graphics g = CreateGraphics()) { if (g.DpiX > 0) Ui.F = g.DpiX / 96f; }
                    Ui.ScaleForm(this, 700, 680);
                    StartPosition = FormStartPosition.Manual;
                    Rectangle wa = Screen.FromControl(this).WorkingArea;
                    Location = new Point(wa.Left + (wa.Width - Width) / 2, wa.Top + (wa.Height - Height) / 2);
                    RelayoutLoginCard();
                }
                catch { }
                EnsureCoreAsync();
                if (minimizedStart) BeginInvoke(new Action(delegate { HideToTray(true); }));
            };
            Resize += delegate { RelayoutLoginCard(); };
            FormClosing += OnFormClosing;
        }

        // ---------- 界面搭建 ----------

        void ChooseServer(Button anchor)
        {
            try {
                var menu = new ContextMenuStrip();
                var reply = CoreApi.Call("GET", "/servers", null);
                foreach (object item in J.Arr(reply, "servers")) {
                    var record = item as Dictionary<string,object>;
                    if (record == null || !J.B(record, "configured")) continue;
                    string id = J.S(record, "id");
                    string caption = J.S(record,"host") + ":" + J.I(record,"port") + "   ·   " + (J.B(record,"online") ? "在线" : "离线") + "   ·   通道 " + J.I(record,"channels");
                    var serverItem = menu.Items.Add(caption, null, delegate { CoreApi.ServerID=id; lastTunnelSig=null; Poll(); }) as ToolStripMenuItem;
                    serverItem.Checked = id == CoreApi.ServerID;
                }
                if (menu.Items.Count > 0) menu.Items.Add(new ToolStripSeparator());
                menu.Items.Add("＋ 添加服务器", null, delegate { ConfigureServer(false); });
                menu.Closed += delegate { BeginInvoke(new Action(menu.Dispose)); };
                menu.Show(anchor,new Point(0,anchor.Height));
            } catch (Exception ex) { MessageBox.Show(ex.Message, "服务器列表"); }
        }

        void ConfigureServer(bool uninstall)
        {
            using (SetupForm dialog = new SetupForm(uninstall ? lastState : null)) {
                if (dialog.ShowDialog(this) == DialogResult.OK) {
                    CoreApi.ServerID = uninstall ? "default" : dialog.ServerID;
                    lastTunnelSig = null;
                }
            }
            Poll();
        }

        void BuildHeader()
        {
            header = new Panel { Dock = DockStyle.Top, Height = 74, BackColor = BG };
            Controls.Add(header);
            var bar = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 6, RowCount = 1,
                Padding = new Padding(18, 0, 18, 0), Margin = Padding.Empty };
            bar.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            foreach (int width in new[]{42,126,96,76}) bar.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,width));
            bar.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,100));
            bar.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,104));
            header.Controls.Add(bar);
            var mark = new PictureBox { SizeMode = PictureBoxSizeMode.Zoom, Size = new Size(34,34), Anchor = AnchorStyles.Left };
            using (var icon = Appearance.BrandIcon(256)) mark.Image = icon.ToBitmap();
            bar.Controls.Add(mark,0,0);
            var logo = new NameLabel { Text = "CyanLink" };
            logo.Font = new Font("Segoe UI",16,FontStyle.Bold);
            logo.Dock = DockStyle.Fill;
            bar.Controls.Add(logo,1,0);
            var servers = MakeButton("服务器", "");
            servers.Size = new Size(88,34); servers.Anchor = AnchorStyles.Left;
            servers.AccessibleName = "切换或添加服务器";
            servers.Click += delegate { ChooseServer(servers); };
            bar.Controls.Add(servers,2,0);
            var settings = MakeButton("设置", "");
            settings.Size = new Size(68,34);
            settings.Anchor = AnchorStyles.Left;
            settings.Click += delegate { ShowSettings(); };
            bar.Controls.Add(settings,3,0);
            headerAccount = new NameLabel { Dock = DockStyle.Fill };
            headerAccount.TextAlign = ContentAlignment.MiddleRight;headerAccount.ForeColor=MUTED;
            bar.Controls.Add(headerAccount,4,0);
            headerStatus = Appearance.Caption("正在启动…",9,true);
            headerStatus.TextAlign=ContentAlignment.MiddleCenter;headerStatus.Anchor=AnchorStyles.Right;
            headerStatus.BackColor=Color.White;headerStatus.Size=new Size(98,32);
            Appearance.Round(headerStatus,16);
            bar.Controls.Add(headerStatus,5,0);
        }

        void BuildBody()
        {
            body = new Panel();
            body.Dock = DockStyle.Fill;
            body.Padding = new Padding(26, 4, 26, 24);
            body.BackColor = BG;
            Controls.Add(body);
            body.BringToFront();

            BuildLoginPage();
            BuildMainPage();
            loginPage.BringToFront();
        }

        void BuildLoginPage()
        {
            loginPage = new Panel();
            loginPage.Dock = DockStyle.Fill;
            loginPage.BackColor = BG;
            body.Controls.Add(loginPage);

            loginCard = new Panel();
            loginCard.Size = new Size(500, 374);
            loginCard.BackColor = SURFACE;
            Appearance.Round(loginCard, 24);
            loginPage.Controls.Add(loginCard);

            // 登录表单
            loginFormPanel = new Panel();
            loginFormPanel.Dock = DockStyle.Fill;
            loginFormPanel.BackColor = SURFACE;
            loginCard.Controls.Add(loginFormPanel);

            var banner = new ServerBanner();
            banner.SetBounds(0, 0, 500, 148);
            loginFormPanel.Controls.Add(banner);
            var title = Appearance.Caption("连接你的服务器", 21, true);
            title.ForeColor = Color.White;
            title.SetBounds(28, 37, 278, 46);
            banner.Controls.Add(title);
            var desc = Appearance.Caption("通过 SSH 配置，或使用已有账号授权。", 10, false);
            desc.ForeColor = Color.FromArgb(192, 227, 219);
            desc.SetBounds(30, 85, 270, 30);
            banner.Controls.Add(desc);

            var setupTitle = Appearance.Caption("首次使用", 13, true);
            setupTitle.SetBounds(28, 166, 430, 29);
            loginFormPanel.Controls.Add(setupTitle);
            var tip = Appearance.Caption("填写服务器 IP 和 SSH 凭据，即可自动安装并连接。", 9, false);
            tip.ForeColor = MUTED;
            tip.SetBounds(29, 199, 444, 24);
            loginFormPanel.Controls.Add(tip);
            Button prepare = MakeButton("配置服务器", "primary");
            prepare.SetBounds(28, 236, 444, 44);
            prepare.Click += delegate { ConfigureServer(false); };
            loginFormPanel.Controls.Add(prepare);
            loginBtn = MakeButton("已有面板账号 · 浏览器授权", "");
            loginBtn.SetBounds(28, 291, 444, 42);
            loginBtn.Click += delegate { StartLogin(); };
            loginFormPanel.Controls.Add(loginBtn);
            loginError = Appearance.Caption("", 9, false);
            loginError.ForeColor = RED;
            loginError.SetBounds(28, 336, 444, 36);
            loginFormPanel.Controls.Add(loginError);

            // 等待确认
            loginWaitPanel = new Panel();
            loginWaitPanel.Dock = DockStyle.Fill;
            loginWaitPanel.BackColor = SURFACE;
            loginWaitPanel.Visible = false;
            loginCard.Controls.Add(loginWaitPanel);

            Label t2 = new Label();
            t2.Text = "等待浏览器确认…";
            t2.Font = new Font("Microsoft YaHei UI", 15F, FontStyle.Bold);
            t2.ForeColor = INK;
            t2.AutoSize = true;
            t2.Location = new Point(30, 30);
            loginWaitPanel.Controls.Add(t2);

            Label d2 = new Label();
            d2.Text = "浏览器里应该已经打开了授权页面，点击「允许登录」即可。\r\n如果没有自动打开，复制下面的授权码或点按钮重新打开。";
            d2.ForeColor = MUTED;
            d2.AutoSize = false;
            d2.Size = new Size(410, 52);
            d2.Location = new Point(32, 74);
            loginWaitPanel.Controls.Add(d2);

            waitCode = new Label();
            waitCode.Text = "--------";
            waitCode.Font = new Font("Consolas", 26F, FontStyle.Bold);
            waitCode.ForeColor = ACCENT;
            waitCode.AutoSize = false;
            waitCode.Size = new Size(410, 52);
            waitCode.TextAlign = ContentAlignment.MiddleCenter;
            waitCode.Location = new Point(30, 140);
            loginWaitPanel.Controls.Add(waitCode);

            waitHint = new Label();
            waitHint.Text = "登录完成后这个窗口会自动进入控制台。";
            waitHint.ForeColor = MUTED;
            waitHint.AutoSize = false;
            waitHint.Size = new Size(410, 24);
            waitHint.TextAlign = ContentAlignment.MiddleCenter;
            waitHint.Location = new Point(30, 196);
            loginWaitPanel.Controls.Add(waitHint);

            reopenBtn = MakeButton("重新打开授权页面", "");
            reopenBtn.Size = new Size(410, 38);
            reopenBtn.Location = new Point(30, 232);
            reopenBtn.Click += delegate
            {
                if (lastVerifyUrl.Length > 0) OpenBrowser(lastVerifyUrl);
            };
            loginWaitPanel.Controls.Add(reopenBtn);

            Button backBtn = MakeButton("取消，返回", "");
            backBtn.Size = new Size(410, 34);
            backBtn.Location = new Point(30, 282);
            backBtn.Click += delegate { loginWaitPanel.Visible = false; loginFormPanel.Visible = true; };
            loginWaitPanel.Controls.Add(backBtn);
        }

        void BuildMainPage()
        {
            mainPage = new Panel();
            mainPage.Dock = DockStyle.Fill;
            mainPage.BackColor = BG;
            mainPage.Visible = false;
            body.Controls.Add(mainPage);

            TableLayoutPanel layout = new TableLayoutPanel();
            layout.Dock = DockStyle.Fill;
            layout.ColumnCount = 1;
            layout.RowCount = 4;
            layout.BackColor = BG;
            layout.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100F));
            layout.RowStyles.Add(new RowStyle(SizeType.Absolute, 124F));
            layout.RowStyles.Add(new RowStyle(SizeType.Absolute, 52F));
            layout.RowStyles.Add(new RowStyle(SizeType.Percent, 100F));
            layout.RowStyles.Add(new RowStyle(SizeType.Absolute, 46F));
            mainPage.Controls.Add(layout);

            // 信息卡
            Panel info = new Panel();
            info.Dock = DockStyle.Fill;
            info.BackColor = SURFACE;
            info.Margin = new Padding(0, 0, 0, 10);
            Appearance.Round(info, 20);
            layout.Controls.Add(info, 0, 0);

            var summary = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 2, RowCount = 1, Margin = Padding.Empty };
            summary.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 57F));
            summary.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 43F));
            info.Controls.Add(summary);
            var serverBlock = new Panel { Dock = DockStyle.Fill, BackColor = Color.FromArgb(19,63,65), Margin = Padding.Empty };
            summary.Controls.Add(serverBlock,0,0);
            var serverCaption = Appearance.Caption("服务器", 9, false);
            serverCaption.ForeColor = Color.FromArgb(175,217,207);
            serverCaption.SetBounds(20,13,200,20);
            serverBlock.Controls.Add(serverCaption);
            serverValue = new NameLabel { Text = "—", Font = bigFont, TextAlign = ContentAlignment.MiddleLeft };
            serverValue.ForeColor = Color.White;
            serverValue.SetBounds(18,35,280,38);
            serverValue.Anchor = AnchorStyles.Top | AnchorStyles.Left;
            serverBlock.Controls.Add(serverValue);
            serverBlock.Layout += delegate { serverValue.Width = Math.Max(1, serverBlock.ClientSize.Width - 2 * serverValue.Left); };
            statusValue = Appearance.Caption("", 9, true);
            statusValue.SetBounds(20,76,250,24);
            serverBlock.Controls.Add(statusValue);

            var grid = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 2, RowCount = 2, Padding = new Padding(12,22,4,14), Margin = Padding.Empty };
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,50));
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,50));
            grid.RowStyles.Add(new RowStyle(SizeType.Absolute,25));
            grid.RowStyles.Add(new RowStyle(SizeType.Absolute,32));
            summary.Controls.Add(grid,1,0);
            accountValue = AddInfoCell(grid, 0, "在线 / 全部通道");
            rangeValue = AddInfoCell(grid, 1, "公网端口范围");

            // 工具栏
            Panel toolbar = new Panel();
            toolbar.Dock = DockStyle.Fill;
            toolbar.BackColor = BG;
            toolbar.Margin = Padding.Empty;
            layout.Controls.Add(toolbar, 0, 1);

            Label listTitle = new Label();
            listTitle.Text = "我的通道";
            listTitle.Font = new Font("Microsoft YaHei UI", 12F, FontStyle.Bold);
            listTitle.ForeColor = INK;
            listTitle.AutoSize = true;
            listTitle.Location = new Point(0, 16);
            toolbar.Controls.Add(listTitle);

            Button addBtn = MakeButton("＋ 新建通道", "primary");
            addBtn.Size = new Size(112, 34);
            addBtn.Location = new Point(toolbar.Width - 112, 10);
            addBtn.Anchor = AnchorStyles.Top | AnchorStyles.Right;
            addBtn.Click += delegate { ShowAddTunnel(); };
            toolbar.Controls.Add(addBtn);

            var more = new ContextMenuStrip();
            more.Items.Add("刷新", null, delegate { Poll(); });
            more.Items.Add("卸载此服务器上的 CyanLink…", null, delegate { ConfigureServer(true); });
            var moreBtn = MakeButton("更多", "");
            moreBtn.SetBounds(0, 10, 60, 34);
            moreBtn.Click += delegate { more.Show(moreBtn, new Point(0, moreBtn.Height)); };
            toolbar.Controls.Add(moreBtn);
            more.Items.Add("退出登录", null, delegate
            {
                if (MessageBox.Show("退出登录后穿透会全部断开，确定吗？", "CyanLink",
                    MessageBoxButtons.YesNo, MessageBoxIcon.Question) != DialogResult.Yes) return;
                try { CoreApi.Call("POST", "/logout", null); }
                catch (Exception ex) { MessageBox.Show(ex.Message, "CyanLink"); }
                lastTunnelSig = "";
                Poll();
            });

            toolbar.Resize += delegate
            {
                addBtn.Left = toolbar.Width - Ui.S(112);
                moreBtn.Left = toolbar.Width - Ui.S(184);

            };

            // 日志（底部）
            Panel logPanel = new Panel();
            logPanel.Dock = DockStyle.Fill;
            logPanel.BackColor = BG;
            logPanel.Margin = new Padding(0, 10, 0, 0);
            layout.Controls.Add(logPanel, 0, 3);

            var logToggle = MakeButton("查看运行日志", "");
            logToggle.SetBounds(0,0,124,32);
            logPanel.Controls.Add(logToggle);
            var historyButton = MakeButton("历史日志", "");
            historyButton.SetBounds(134,0,100,32);
            historyButton.Click += delegate { using (var dialog = new HistoryDialog(CoreApi.ServerID)) dialog.ShowDialog(this); };
            logPanel.Controls.Add(historyButton);
            logToggle.Click += delegate {
                bool expanded = !logBox.Visible;
                layout.RowStyles[3].Height = Ui.S(expanded ? 136 : 46);
                logBox.Visible = expanded;
                logToggle.Text = expanded ? "收起运行日志" : "查看运行日志";
            };

            logBox = new TextBox();
            logBox.Multiline = true;
            logBox.Visible = false;
            logBox.ReadOnly = true;
            logBox.ScrollBars = ScrollBars.Vertical;
            logBox.BackColor = SURFACE;
            logBox.BorderStyle = BorderStyle.None;
            logBox.ForeColor = MUTED;
            logBox.Font = new Font("Consolas", 8.25F);
            logBox.Location = new Point(0, 40);
            logBox.Size = new Size(logPanel.Width, Math.Max(2,logPanel.Height - 40));
            logBox.Anchor = AnchorStyles.Top | AnchorStyles.Bottom | AnchorStyles.Left | AnchorStyles.Right;
            logPanel.Controls.Add(logBox);
            logPanel.Resize += delegate
            {
                logBox.Left = 0;
                logBox.Top = Ui.S(40);
                logBox.Width = Math.Max(100, logPanel.Width);
                logBox.Height = Math.Max(30, logPanel.Height - Ui.S(44));
            };

            // 穿透列表容器
            Panel tunnelHost = new Panel();
            tunnelHost.Dock = DockStyle.Fill;
            tunnelHost.BackColor = BG;
            tunnelHost.Margin = Padding.Empty;
            layout.Controls.Add(tunnelHost, 0, 2);

            tunnelFlow = new FlowLayoutPanel();
            tunnelFlow.Dock = DockStyle.Fill;
            tunnelFlow.AutoScroll = true;
            tunnelFlow.FlowDirection = FlowDirection.TopDown;
            tunnelFlow.WrapContents = false;
            tunnelFlow.BackColor = BG;
            tunnelFlow.Resize += delegate { ResizeTunnelRows(); };
            tunnelHost.Controls.Add(tunnelFlow);

            tunnelEmpty = new Label();
            tunnelEmpty.Text = "还没有通道。点「新建通道」映射第一个本地端口。";
            tunnelEmpty.ForeColor = MUTED;
            tunnelEmpty.AutoSize = false;
            tunnelEmpty.TextAlign = ContentAlignment.MiddleCenter;
            tunnelEmpty.Dock = DockStyle.Fill;
            tunnelEmpty.BackColor = SURFACE;
            Appearance.Round(tunnelEmpty, 20);
            tunnelHost.Controls.Add(tunnelEmpty);
            tunnelEmpty.BringToFront();
        }

        Label AddInfoCell(TableLayoutPanel grid, int col, string title)
        {
            Label t = new Label();
            t.Text = title;
            t.ForeColor = MUTED;
            t.Dock = DockStyle.Fill;
            t.TextAlign = ContentAlignment.BottomLeft;
            t.Font = new Font("Microsoft YaHei UI", 8.5F);
            grid.Controls.Add(t, col, 0);

            Label v = new Label();
            v.Text = "—";
            v.ForeColor = INK;
            v.Dock = DockStyle.Fill;
            v.TextAlign = ContentAlignment.TopLeft;
            v.Font = new Font("Microsoft YaHei UI", col == 0 ? 15F : 10F, FontStyle.Bold);
            v.AutoEllipsis = true;
            grid.Controls.Add(v, col, 1);
            return v;
        }

        Button MakeButton(string text, string kind)
        {
            var button = new SoftButton { Text = text };
            if (kind == "primary") { button.BackColor = ACCENT; button.ForeColor = Color.White; }
            if (kind == "danger") { button.BackColor = Color.FromArgb(251,238,237); button.ForeColor = RED; }
            return button;
        }

        void BuildTray()
        {
            trayMenu = new ContextMenuStrip();
            trayMenu.Items.Add("显示主界面", null, delegate { ShowFromTray(); });
            trayMenu.Items.Add("添加穿透", null, delegate { ShowFromTray(); ShowAddTunnel(); });
            trayMenu.Items.Add(new ToolStripSeparator());
            trayMenu.Items.Add("退出 CyanLink", null, delegate { ExitApp(); });

            tray = new NotifyIcon();
            tray.Text = "CyanLink 青链内网穿透";
            tray.Icon = Appearance.BrandIcon(Math.Max(16,SystemInformation.SmallIconSize.Width));
            tray.ContextMenuStrip = trayMenu;
            tray.Visible = true;
            tray.DoubleClick += delegate { ShowFromTray(); };
        }

        // ---------- 状态处理 ----------

        void Poll()
        {
            Dictionary<string, object> st;
            try
            {
                if (CoreApi.Token.Length == 0 && !CoreApi.LoadToken())
                {
                    MarkCoreUnavailable();
                    HeaderState("● 正在启动核心…", AMBER);
                    EnsureCoreAsync();
                    return;
                }
                var directory = CoreApi.Call("GET", "/servers", null);
                var entries = J.Arr(directory,"servers");
                bool found = false;
                foreach (object entry in entries) if (J.S(entry as Dictionary<string,object>,"id")==CoreApi.ServerID) found=true;
                if (!found && entries.Length>0) { CoreApi.ServerID=J.S(entries[0] as Dictionary<string,object>,"id"); lastTunnelSig=null; }
                st = CoreApi.Call("GET", "/state", null);
                st["auto_start"] = J.B(directory,"auto_start");
            }
            catch (Exception)
            {
                MarkCoreUnavailable();
                HeaderState("● 核心未运行", RED);
                EnsureCoreAsync();
                return;
            }
            coreUnavailable = false;
            lastState = st;
            try
            {
                ApplyState(st);
            }
            catch (Exception ex)
            {
                HeaderState("● 界面更新失败", RED);
                try { logBox.Text = ex.ToString(); } catch { }
            }
        }

        void MarkCoreUnavailable()
        {
            coreUnavailable = true;
            if (J.B(lastState,"logged_in")) UpdateTunnels(lastState);
        }

        void ApplyState(Dictionary<string, object> st)
        {
            bool loggedIn = J.B(st, "logged_in");
            bool connected = J.B(st, "connected");
            string user = J.S(st, "username");
            string server = J.S(st, "server");
            string lastErr = J.S(st, "last_error");

            object[] pr = J.Arr(st, "port_range");
            if (pr.Length == 2)
            {
                rangeLo = Convert.ToInt32(pr[0], CultureInfo.InvariantCulture);
                rangeHi = Convert.ToInt32(pr[1], CultureInfo.InvariantCulture);
            }

            if (!loggedIn)
            {
                HeaderState("● 待连接", MUTED);
                headerAccount.Text = "";
                ShowLoginPage(st);
                return;
            }

            headerAccount.Text = "账号 " + user;
            if (connected)
                HeaderState("● 已连接", GREEN);
            else
                HeaderState("● 正在重连…", AMBER);

            loginPage.Visible = false;
            mainPage.Visible = true;
            mainPage.BringToFront();

            serverValue.Text = server + ":" + J.I(st,"control_port");
            statusValue.Text = connected ? "已连接" : "重连中";
            statusValue.ForeColor = connected ? Color.FromArgb(154, 241, 201) : Color.FromArgb(255, 209, 127);
            if (!connected && lastErr.Length > 0) statusValue.Text = "重连中";
            object[] channels = J.Arr(st, "tunnels");
            int online = 0;
            foreach (object item in channels) {
                var channel = item as Dictionary<string, object>;
                if (channel != null && J.S(channel, "status") == "online") online++;
            }
            accountValue.Text = online + " / " + channels.Length;
            rangeValue.Text = rangeLo.ToString(CultureInfo.InvariantCulture) + "–" + rangeHi.ToString(CultureInfo.InvariantCulture);

            UpdateTunnels(st);
            UpdateLogs(st);
            tray.Text = "CyanLink · " + (connected ? "已连接" : "重连中");
        }

        void ShowLoginPage(Dictionary<string, object> st)
        {
            loginPage.Visible = true;
            loginPage.BringToFront();
            mainPage.Visible = false;

            Dictionary<string, object> login = J.Obj(st, "login");
            string status = J.S(login, "status");
            string err = J.S(login, "error");
            if (status == "waiting" || status == "approved")
            {
                loginWaitPanel.Visible = true;
                loginFormPanel.Visible = false;
                waitCode.Text = J.S(login, "user_code");
                lastVerifyUrl = J.S(login, "verify_url");
            }
            else
            {
                loginWaitPanel.Visible = false;
                loginFormPanel.Visible = true;
                if (status == "denied") loginError.Text = "登录被拒绝。可以重新点击登录。";
                else if (status == "expired") loginError.Text = "授权码已过期，请重新点击登录。";
                else if (err.Length > 0) loginError.Text = err;
                else if (J.S(st, "last_error").Length > 0) loginError.Text = J.S(st, "last_error");
            }
            RelayoutLoginCard();
        }

        void RelayoutLoginCard()
        {
            if (loginCard == null || loginPage == null) return;
            int x = Math.Max(10, (loginPage.ClientSize.Width - loginCard.Width) / 2);
            int y = Math.Max(10, (loginPage.ClientSize.Height - loginCard.Height) / 2);
            loginCard.Location = new Point(x, y);
        }

        void HeaderState(string text, Color color)
        {
            headerStatus.Text = text;
            headerStatus.ForeColor = color;
        }

        void UpdateLogs(Dictionary<string, object> st)
        {
            object[] logs = J.Arr(st, "logs");
            StringBuilder sb = new StringBuilder();
            for (int i = 0; i < logs.Length; i++)
            {
                if (logs[i] != null) sb.AppendLine(logs[i].ToString());
            }
            string text = sb.ToString();
            if (logBox.Text != text)
            {
                logBox.Text = text;
                logBox.SelectionStart = logBox.TextLength;
                logBox.ScrollToCaret();
            }
        }

        static Dictionary<int,string> LocalListeners()
        {
            var ports = new Dictionary<int,string>();
            try {
                foreach (var endpoint in System.Net.NetworkInformation.IPGlobalProperties.GetIPGlobalProperties().GetActiveTcpListeners()) {
                    if (endpoint.Address.Equals(IPAddress.Loopback) || endpoint.Address.Equals(IPAddress.Any))
                        ports[endpoint.Port] = "已监听";
                    else if (endpoint.Address.Equals(IPAddress.IPv6Any) && !ports.ContainsKey(endpoint.Port))
                        ports[endpoint.Port] = "待实测";
                }
            } catch (System.Net.NetworkInformation.NetworkInformationException) { return null; }
            return ports;
        }

        bool coreUnavailable;
        void UpdateTunnels(Dictionary<string, object> st)
        {
            object[] tunnels = J.Arr(st, "tunnels");
            var listeners = tunnels.Length == 0 ? null : LocalListeners();
            StringBuilder sig = new StringBuilder();
            sig.Append(coreUnavailable);
            for (int i = 0; i < tunnels.Length; i++)
            {
                Dictionary<string, object> t = tunnels[i] as Dictionary<string, object>;
                if (t == null) continue;
                string localStatus;
                if (listeners == null) localStatus = "未知";
                else if (!listeners.TryGetValue(J.I(t,"local_port"), out localStatus)) localStatus = "未监听";
                t["local_status"] = localStatus;
                sig.Append(localStatus).Append(J.S(t,"error")).Append(J.S(t,"public_url"));
                sig.Append(J.S(t, "id")).Append('|')
                   .Append(J.I(t, "local_port")).Append('|')
                   .Append(J.I(t, "remote_port")).Append('|')
                   .Append(J.S(t, "status")).Append('|')
                   .Append(J.B(t, "enabled")).Append('|')
                   .Append(J.L(t, "conns")).Append('|')
                   .Append(J.L(t, "bytes_in")).Append('|')
                   .Append(J.L(t, "bytes_out")).Append(';');
            }
            string s = sig.ToString();
            if (s == lastTunnelSig) return;
            lastTunnelSig = s;

            tunnelFlow.SuspendLayout();
            Control[] oldRows = new Control[tunnelFlow.Controls.Count];
            tunnelFlow.Controls.CopyTo(oldRows, 0);
            foreach (Control c in oldRows) c.Dispose();
            tunnelFlow.Controls.Clear();

            if (tunnels.Length == 0)
            {
                tunnelEmpty.Visible = true;
                tunnelEmpty.BringToFront();
                tunnelFlow.ResumeLayout();
                return;
            }
            tunnelEmpty.Visible = false;
            for (int i = 0; i < tunnels.Length; i++)
            {
                Dictionary<string, object> t = tunnels[i] as Dictionary<string, object>;
                if (t == null) continue;
                tunnelFlow.Controls.Add(MakeTunnelRow(t));
            }
            tunnelFlow.ResumeLayout();
            ResizeTunnelRows();
        }

        void ResizeTunnelRows()
        {
            if (tunnelFlow == null) return;
            int w = tunnelFlow.ClientSize.Width - (tunnelFlow.VerticalScroll.Visible ? SystemInformation.VerticalScrollBarWidth : 0) - Ui.S(1);
            if (w < 320) w = 320;
            foreach (Control c in tunnelFlow.Controls)
            {
                if (!(c is Panel)) continue;
                c.Width = w;
                // 行内右侧控件（状态/按钮）按当前宽度重新贴右，减少 Anchor 在缩放下的漂移
                object[] refs = c.Tag as object[];
                if (refs != null && refs.Length == 4)
                {
                    Control st = (Control)refs[0];
                    Control copy = (Control)refs[1];
                    Control toggle = (Control)refs[2];
                    Control del = (Control)refs[3];
                    if (st != null) st.Left = w - Ui.S(184);
                    if (copy != null) copy.Left = w - Ui.S(234);
                    if (toggle != null) toggle.Left = w - Ui.S(158);
                    if (del != null) del.Left = w - Ui.S(94);
                }
            }
        }

        Panel MakeTunnelRow(Dictionary<string, object> t)
        {
            string id = J.S(t, "id");
            int local = J.I(t, "local_port");
            int remote = J.I(t, "remote_port");
            string status = J.S(t, "status");
            string url = J.S(t, "public_url");
            string err = J.S(t, "error");
            long conns = J.L(t, "conns");
            long bin = J.L(t, "bytes_in");
            long bout = J.L(t, "bytes_out");
            bool enabled = J.B(t, "enabled");

            Panel row = new Panel();
            row.Height = 173;
            row.Width = 600;
            row.BackColor = SURFACE;
            row.Margin = new Padding(0, 0, 0, 10);
            // 行内控件以 96dpi 设计，最后统一缩放
            System.Action scaleRow = delegate { row.Width = Ui.S(600); row.Height = Ui.S(173); row.Margin = new Padding(0, 0, 0, Ui.S(10)); Ui.ScaleTree(row); };
            Appearance.Round(row, 16);

            Label title = new Label();
            title.Text = "本地 :" + local + "   →   公网 :" + remote;
            title.Font = boldFont;
            title.ForeColor = INK;
            title.AutoSize = false;
            title.Size = new Size(300, 24);
            title.Location = new Point(14, 43);
            title.Anchor = AnchorStyles.Top | AnchorStyles.Left;
            row.Controls.Add(title);

            Label link = new Label();
            link.Text = url;
            link.ForeColor = ACCENT;
            link.Font = new Font("Microsoft YaHei UI", 9F);
            link.AutoSize = false;
            link.Size = new Size(300, 20);
            link.Location = new Point(14, 94);
            link.Cursor = Cursors.Hand;
            link.Click += delegate { OpenBrowser(url); };
            row.Controls.Add(link);

            Label hint = new Label();
            hint.Text = enabled ? "连接 " + conns + " 次   ↓" + FmtBytes(bin) + "   ↑" + FmtBytes(bout) : "已停用（不占公网端口）";
            hint.ForeColor = MUTED;
            hint.Font = new Font("Microsoft YaHei UI", 8.5F);
            hint.AutoSize = false;
            hint.Size = new Size(300, 20);
            hint.Location = new Point(14, 122);
            row.Controls.Add(hint);

            Label st = new Label();
            st.AutoSize = false;
            st.Size = new Size(170, 22);
            st.TextAlign = ContentAlignment.MiddleRight;
            st.Font = new Font("Microsoft YaHei UI", 9F, FontStyle.Bold);
            st.Anchor = AnchorStyles.Top | AnchorStyles.Right;
            st.Location = new Point(row.Width - 184, 68);
            string stText = "云端 · 未知";
            Color stColor = MUTED;
            if (status == "online") { stText = "云端 · 已注册"; stColor = GREEN; }
            else if (status == "pending") { stText = "云端 · 注册中"; stColor = AMBER; }
            else if (status == "disabled") { stText = "云端 · 已停用"; stColor = MUTED; }
            else if (status == "error") { stText = "云端 · 注册失败"; stColor = RED; }
            else if (status == "offline") { stText = "云端 · 离线"; stColor = MUTED; }
            if (coreUnavailable) { stText = "云端 · 状态未知"; stColor = MUTED; }
            var localState = J.S(t, "local_status");
            var localBadge = Appearance.Caption("本地 · " + localState, 9, true);
            localBadge.ForeColor = localState == "已监听" ? GREEN : localState == "未监听" ? RED : MUTED;
            localBadge.SetBounds(14, 68, 160, 22);
            row.Controls.Add(localBadge);
            st.Text = stText;
            st.ForeColor = stColor;
            st.Anchor = AnchorStyles.Top | AnchorStyles.Left;
            row.Controls.Add(st);

            if (status == "error" && err.Length > 0)
            {
                ToolTip tip = new ToolTip();
                tip.SetToolTip(st, err);
            }

            Button copy = MakeButton("复制地址", "small");
            copy.Size = new Size(72, 26);
            copy.Location = new Point(row.Width - 234, 99);
            copy.Anchor = AnchorStyles.Top | AnchorStyles.Left;
            copy.Click += delegate
            {
                try { Clipboard.SetText(url); MessageBox.Show("已复制：\r\n" + url, "CyanLink", MessageBoxButtons.OK, MessageBoxIcon.Information); }
                catch { }
            };
            row.Controls.Add(copy);

            Button toggle = MakeButton(enabled ? "停用" : "启用", "small");
            toggle.Size = new Size(58, 26);
            toggle.Location = new Point(row.Width - 158, 99);
            toggle.Anchor = AnchorStyles.Top | AnchorStyles.Left;
            toggle.Click += delegate
            {
                Dictionary<string, object> body = new Dictionary<string, object>();
                body["id"] = id;
                body["enabled"] = !enabled;
                try { CoreApi.Call("POST", "/tunnels/update", body); lastTunnelSig = ""; Poll(); }
                catch (Exception ex) { MessageBox.Show(ex.Message, "CyanLink"); }
            };
            row.Controls.Add(toggle);

            Button del = MakeButton("删除", "danger");
            del.Size = new Size(58, 26);
            del.Location = new Point(row.Width - 94, 99);
            del.Anchor = AnchorStyles.Top | AnchorStyles.Left;
            del.Click += delegate
            {
                if (MessageBox.Show("确定删除这条穿透吗？\r\n本地 :" + local + " → 公网 :" + remote,
                    "CyanLink", MessageBoxButtons.YesNo, MessageBoxIcon.Question) != DialogResult.Yes) return;
                Dictionary<string, object> body = new Dictionary<string, object>();
                body["id"] = id;
                try {
                    string path = LineProject.Location(CoreApi.ServerID, id);
                    CoreApi.Call("POST", "/tunnels/delete", body);
                    lastTunnelSig = ""; Poll();
                    if (File.Exists(path)) File.Delete(path);
                }
                catch (Exception ex) { MessageBox.Show(ex.Message, "CyanLink"); }
            };
            row.Controls.Add(del);

            string lineDescription = "服务器 " + J.S(lastState,"server") + " 公网 :" + remote + " 线路 " + id;
            string projectPath = LineProject.Location(CoreApi.ServerID, id);
            var project = new LineProject();
            string readError = "";
            try { project = LineProject.Read(projectPath); }
            catch (Exception ex) { readError = ex.Message; }
            var note = new NameLabel { Text = readError.Length > 0 ? "无法读取线路备注" : project.Note };
            if (String.IsNullOrWhiteSpace(note.Text)) note.Text = "线路 · " + remote;
            note.Font = bigFont;
            note.SetBounds(14, 5, 570, 36);
            row.Controls.Add(note);
            Button edit = MakeButton("备注与项目", "small");
            edit.SetBounds(356, 134, 92, 28);
            edit.Click += delegate {
                try {
                    using (var editor = new LineProjectDialog(LineProject.Read(projectPath))) {
                        if (editor.ShowDialog(this) != DialogResult.OK) return;
                        editor.Value.Save(projectPath);
                        DesktopLog.Write(lineDescription + " 已保存备注与项目设置");
                    }
                    lastTunnelSig = null;
                    UpdateTunnels(lastState);
                } catch (Exception ex) { MessageBox.Show(this, ex.Message, "线路设置"); }
            };
            row.Controls.Add(edit);
            Button start = MakeButton("启动项目", "small");
            start.Enabled = !String.IsNullOrWhiteSpace(project.Command);
            start.SetBounds(456, 134, 84, 28);
            start.Click += delegate {
                try {
                    var process = LineProject.Read(projectPath).Start();
                    int pid = process.Id;
                    DesktopLog.Write(lineDescription + " 已启动项目命令 PID=" + pid);
                    process.Exited += delegate {
                        try { DesktopLog.Write(lineDescription + " 项目命令已结束 PID=" + pid + " 退出码=" + process.ExitCode); }
                        finally { process.Dispose(); }
                    };
                    process.EnableRaisingEvents = true;
                }
                catch (Exception ex) { DesktopLog.Write(lineDescription + " 项目启动失败：" + ex.Message); MessageBox.Show(this, ex.Message, "项目启动失败"); }
            };
            row.Controls.Add(start);
            var probe = MakeButton("检测连通性", "small");
            probe.SetBounds(370, 43, 96, 26);
            probe.Click += delegate {
                using (var dialog = new PortCheckDialog(local, remote, url, enabled, stText)) dialog.ShowDialog(this);
            };
            row.Controls.Add(probe);
            scaleRow();
            row.Resize += delegate {
                edit.Left = row.Width - Ui.S(234);
                start.Left = row.Width - Ui.S(134);
                note.Width = Math.Max(1, row.ClientSize.Width - 2 * note.Left);
                probe.Left = row.Width - probe.Width - Ui.S(14);
                link.Width = Math.Max(1, row.Width - Ui.S(254));
            };
            row.Tag = new object[] { st, copy, toggle, del };
            return row;
        }

        static string FmtBytes(long n)
        {
            if (n < 1024) return n + " B";
            double v = n;
            string[] units = { "KB", "MB", "GB", "TB" };
            int i = -1;
            do { v /= 1024; i++; } while (v >= 1024 && i < units.Length - 1);
            return (v >= 100 ? v.ToString("F0") : v.ToString("F1")) + " " + units[i];
        }

        // ---------- 操作 ----------

        void EnsureCoreAsync()
        {
            try { if (CoreApi.LoadToken()) { CoreApi.Call("GET", "/health", null); return; } } catch { }
            if (coreProc != null && !coreProc.HasExited) return;
            if ((DateTime.Now - lastCoreTry).TotalSeconds < 3) return;
            lastCoreTry = DateTime.Now;
            if (coreStartFailed) return;

            string dir = AppDomain.CurrentDomain.BaseDirectory;
            string[] candidates = new string[]
            {
                Path.Combine(dir, "bin", "cyanlink-core.exe"),
                Path.Combine(dir, "cyanlink-core.exe")
            };
            string exe = null;
            foreach (string c in candidates)
            {
                if (File.Exists(c)) { exe = c; break; }
            }
            if (exe == null)
            {
                coreStartFailed = true;
                HeaderState("● 核心缺失", RED);
                MessageBox.Show("找不到 cyanlink-core.exe。\r\n请把压缩包完整解压后再运行启动器（不要只拖出来一个 exe）。",
                    "CyanLink", MessageBoxButtons.OK, MessageBoxIcon.Error);
                return;
            }
            try
            {
                ProcessStartInfo psi = new ProcessStartInfo(exe, "-api 127.0.0.1:37901 -dir \"" + CoreApi.DataDir() + "\"");
                psi.UseShellExecute = false;
                psi.CreateNoWindow = true;
                psi.WorkingDirectory = Path.GetDirectoryName(exe);
                coreProc = Process.Start(psi);
                coreStartFailed = false;
                CoreApi.LoadToken();
            }
            catch (Exception ex)
            {
                coreStartFailed = true;
                MessageBox.Show("启动核心失败：" + ex.Message, "CyanLink", MessageBoxButtons.OK, MessageBoxIcon.Error);
            }
        }

        void StartLogin()
        {
            loginError.Text = "";
            loginBtn.Enabled = false;
            loginBtn.Text = "正在打开浏览器…";
            try
            {
                Dictionary<string, object> r = CoreApi.Call("POST", "/login/start", new Dictionary<string, object>());
                lastVerifyUrl = J.S(r, "verify_url");
                waitCode.Text = J.S(r, "user_code");
                loginWaitPanel.Visible = true;
                loginFormPanel.Visible = false;
                OpenBrowser(lastVerifyUrl);
            }
            catch (Exception ex)
            {
                loginError.Text = ex.Message;
            }
            finally
            {
                loginBtn.Enabled = true;
                loginBtn.Text = "登录（打开浏览器授权）";
            }
        }

        void OpenBrowser(string url)
        {
            if (string.IsNullOrEmpty(url)) return;
            if (Environment.GetEnvironmentVariable("CYANLINK_TEST_NO_BROWSER") == "1") return;
            try
            {
                ProcessStartInfo psi = new ProcessStartInfo(url);
                psi.UseShellExecute = true;
                Process.Start(psi);
            }
            catch (Exception ex)
            {
                MessageBox.Show("打开浏览器失败：" + ex.Message + "\r\n请手动访问：" + url, "CyanLink");
            }
        }

        void ShowAddTunnel()
        {
            if (lastState == null || !J.B(lastState, "logged_in"))
            {
                MessageBox.Show("请先登录。", "CyanLink", MessageBoxButtons.OK, MessageBoxIcon.Information);
                return;
            }
            using (AddTunnelDialog dlg = new AddTunnelDialog(this, rangeLo, rangeHi))
            {
                if (dlg.ShowDialog(this) == DialogResult.OK)
                {
                    lastTunnelSig = "";
                    Poll();
                }
            }
        }

        void ShowSettings()
        {
            using (SettingsDialog dlg = new SettingsDialog(lastState))
            {
                if (dlg.ShowDialog(this) == DialogResult.OK)
                {
                    lastTunnelSig = "";
                }
            }
        }

        public void ShowFromTray()
        {
            Show();
            WindowState = FormWindowState.Normal;
            Activate();
        }

        void HideToTray(bool startup)
        {
            Hide();
            if (!balloonShown && !startup)
            {
                balloonShown = true;
                tray.BalloonTipTitle = "CyanLink 仍在后台运行";
                tray.BalloonTipText = "穿透保持连接中。要完全退出，请右键点击托盘图标选择「退出」。";
                tray.ShowBalloonTip(3000);
            }
        }

        void OnFormClosing(object sender, FormClosingEventArgs e)
        {
            if (exiting) return;
            if (e.CloseReason == CloseReason.UserClosing)
            {
                e.Cancel = true;
                HideToTray(false);
            }
        }

        void ExitApp()
        {
            if (MessageBox.Show("确定退出 CyanLink 吗？退出后所有穿透都会断开。", "CyanLink",
                MessageBoxButtons.YesNo, MessageBoxIcon.Question) != DialogResult.Yes) return;
            exiting = true;
            pollTimer.Stop();
            try
            {
                if (tray != null) tray.Visible = false;
            }
            catch { }
            try
            {
                if (coreProc != null && !coreProc.HasExited) coreProc.Kill();
            }
            catch { }
            Application.Exit();
        }
    }

    // ---------- 添加穿透对话框 ----------
    class AddTunnelDialog : Form
    {
        MainForm owner;
        int rangeLo, rangeHi;
        LineProject draftProject;
        ComboBox localBox;
        TextBox remoteBox;
        Label localHint, remoteHint, dialogError;
        readonly ComboBox protocol = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList };
        readonly TextBox publicName = new TextBox();
        Button autoBtn, checkBtn, okBtn;

        public AddTunnelDialog(MainForm o, int lo, int hi)
        {
            owner = o;
            rangeLo = lo;
            rangeHi = hi;
            Text = "新建通道";
            ClientSize = new Size(440, 430);
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = false;
            MinimizeBox = false;
            StartPosition = FormStartPosition.CenterParent;
            BackColor = Appearance.Canvas;
            Font = new Font("Microsoft YaHei UI", 9F);
            ShowInTaskbar = false;

            Label title = new Label();
            title.Text = "新建通道";
            title.Font = new Font("Microsoft YaHei UI", 14F, FontStyle.Bold);
            title.AutoSize = true;
            title.Location = new Point(20, 16);
            Controls.Add(title);

            Label desc = new Label();
            desc.Text = "把本机某个端口映射到服务器的公网端口，别人就能通过公网访问它。";
            desc.ForeColor = Appearance.Secondary;
            desc.AutoSize = false;
            desc.Size = new Size(400, 40);
            desc.Location = new Point(22, 50);
            Controls.Add(desc);

            Label l1 = new Label();
            l1.Text = "本地端口（这台电脑上正在运行的服务）";
            l1.AutoSize = true;
            l1.Location = new Point(22, 98);
            Controls.Add(l1);

            localBox = new ComboBox();
            var ports = new SortedSet<int>();
            foreach (IPEndPoint endpoint in System.Net.NetworkInformation.IPGlobalProperties.GetIPGlobalProperties().GetActiveTcpListeners()) {
                if (endpoint.Address.Equals(IPAddress.Any) || endpoint.Address.Equals(IPAddress.Loopback) || endpoint.Address.Equals(IPAddress.IPv6Any))
                    if (endpoint.Port != CoreApi.Port) ports.Add(endpoint.Port);
            }
            foreach (int port in ports) localBox.Items.Add(port.ToString());
            localBox.Location = new Point(22, 122);
            localBox.Size = new Size(240, 30);
            localBox.Font = new Font("Consolas", 11F);
            localBox.Text = "8080";
            localBox.AccessibleName = "本地端口";
            Controls.Add(localBox);

            Button localCheck = MakeSmall("检测");
            localCheck.Location = new Point(270, 121);
            localCheck.Size = new Size(72, 30);
            localCheck.Click += delegate { CheckLocal(); };
            Controls.Add(localCheck);

            localHint = new Label();
            localHint.Text = "选择本机正在监听的端口，也可以直接输入。";
            localHint.ForeColor = Appearance.Secondary;
            localHint.AutoSize = false;
            localHint.Size = new Size(400, 20);
            localHint.Location = new Point(24, 160);
            Controls.Add(localHint);

            Label l2 = new Label();
            l2.Text = "公网端口（" + rangeLo + "–" + rangeHi + "）";
            l2.AutoSize = true;
            l2.Location = new Point(22, 190);
            Controls.Add(l2);

            remoteBox = new TextBox();
            remoteBox.Location = new Point(22, 214);
            remoteBox.Size = new Size(240, 30);
            remoteBox.Font = new Font("Consolas", 11F);
            remoteBox.Text = (rangeLo + 1).ToString(CultureInfo.InvariantCulture);
            remoteBox.AccessibleName = "公网端口";
            Controls.Add(remoteBox);

            checkBtn = MakeSmall("检测");
            checkBtn.Location = new Point(270, 213);
            checkBtn.Size = new Size(64, 30);
            checkBtn.Click += delegate { CheckRemote(); };
            Controls.Add(checkBtn);

            autoBtn = MakeSmall("自动选");
            autoBtn.Location = new Point(340, 213);
            autoBtn.Size = new Size(72, 30);
            autoBtn.Click += delegate { AutoPick(); };
            Controls.Add(autoBtn);

            remoteHint = new Label();
            remoteHint.Text = "可检测或自动选择空闲端口。";
            remoteHint.ForeColor = Appearance.Secondary;
            remoteHint.AutoSize = false;
            remoteHint.Size = new Size(193, 36);
            remoteHint.Location = new Point(24, 254);
            Controls.Add(remoteHint);

            protocol.Items.AddRange(new object[] { "TCP / HTTP", "HTTPS → 本地 HTTP", "HTTPS → 本地 HTTPS" });
            protocol.SelectedIndex = 0;
            protocol.AccessibleName = "通道协议";
            protocol.SetBounds(22, 284, 184, 28);
            Controls.Add(protocol);
            var nameLabel = Appearance.Caption("公网域名（留空使用服务器 IP）", 9, false);
            nameLabel.SetBounds(218,258,208,22);
            Controls.Add(nameLabel);
            publicName.AccessibleName = "公网域名";
            publicName.SetBounds(218,284,200,28);
            Controls.Add(publicName);
            nameLabel.Visible = publicName.Visible = false;
            protocol.SelectedIndexChanged += delegate {
                nameLabel.Visible = publicName.Visible = protocol.SelectedIndex != 0;
                dialogError.Text = protocol.SelectedIndex == 1 ? "保存时选择此域名的 PEM 证书链和私钥。" :
                    protocol.SelectedIndex == 2 ? "本地 HTTPS 服务负责提供域名对应的证书。" : "";
            };
            dialogError = new Label();
            dialogError.Text = "";
            dialogError.ForeColor = Color.FromArgb(185, 28, 28);
            dialogError.AutoSize = false;
            dialogError.Size = new Size(400, 40);
            dialogError.Location = new Point(24, 322);
            Controls.Add(dialogError);

            var projectSettings = MakeSmall("备注与项目");
            projectSettings.SetBounds(22, 372, 108, 34);
            projectSettings.Click += delegate {
                using (var editor = new LineProjectDialog(draftProject ?? new LineProject())) {
                    if (editor.ShowDialog(this) == DialogResult.OK) draftProject = editor.Value;
                }
            };
            Controls.Add(projectSettings);

            Button cancel = MakeSmall("取消");
            cancel.Location = new Point(220, 372);
            cancel.Size = new Size(88, 34);
            cancel.Click += delegate { DialogResult = DialogResult.Cancel; Close(); };
            Controls.Add(cancel);

            okBtn = MakeSmall("保存并启动");
            okBtn.Location = new Point(316, 372);
            okBtn.Size = new Size(104, 34);
            okBtn.BackColor = Appearance.Teal;
            okBtn.ForeColor = Color.White;
            okBtn.FlatAppearance.BorderColor = Appearance.Teal;
            okBtn.Click += delegate { Save(); };
            Controls.Add(okBtn);
            Appearance.WrapField(localBox);
            Appearance.WrapField(remoteBox);
            Ui.ScaleForm(this, 440, 430);
        }

        Button MakeSmall(string text)
        {
            return new SoftButton { Text = text };
        }

        int ParsePort(Control box)
        {
            int p;
            if (!int.TryParse(box.Text.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, out p)) return -1;
            return p;
        }

        void CheckLocal()
        {
            int p = ParsePort(localBox);
            if (p <= 0 || p > 65535) { localHint.Text = "端口号无效"; localHint.ForeColor = Color.FromArgb(185, 28, 28); return; }
            try
            {
                Dictionary<string, object> body = new Dictionary<string, object>();
                body["port"] = p;
                Dictionary<string, object> r = CoreApi.Call("POST", "/ports/localcheck", body);
                bool ok = J.B(r, "listening");
                localHint.Text = ok ? "✓ 本机 :" + p + " 正在监听，可以穿透" : "⚠ " + J.S(r, "reason");
                localHint.ForeColor = ok ? Color.FromArgb(21, 128, 61) : Color.FromArgb(180, 83, 9);
            }
            catch (Exception ex) { localHint.Text = ex.Message; localHint.ForeColor = Color.FromArgb(185, 28, 28); }
        }

        void CheckRemote()
        {
            int p = ParsePort(remoteBox);
            if (p < rangeLo || p > rangeHi)
            {
                remoteHint.Text = "公网端口必须在 " + rangeLo + "–" + rangeHi + " 之间";
                remoteHint.ForeColor = Color.FromArgb(185, 28, 28);
                return;
            }
            try
            {
                Dictionary<string, object> body = new Dictionary<string, object>();
                body["port"] = p;
                Dictionary<string, object> r = CoreApi.Call("POST", "/ports/check", body);
                bool ok = J.B(r, "available");
                remoteHint.Text = ok ? "✓ 公网端口 " + p + " 空闲，可以用" : "✗ " + J.S(r, "reason");
                remoteHint.ForeColor = ok ? Color.FromArgb(21, 128, 61) : Color.FromArgb(185, 28, 28);
            }
            catch (Exception ex) { remoteHint.Text = ex.Message; remoteHint.ForeColor = Color.FromArgb(185, 28, 28); }
        }

        void AutoPick()
        {
            autoBtn.Enabled = false;
            try
            {
                Dictionary<string, object> r = CoreApi.Call("POST", "/ports/auto", new Dictionary<string, object>());
                int p = J.I(r, "port");
                if (p > 0)
                {
                    remoteBox.Text = p.ToString(CultureInfo.InvariantCulture);
                    remoteHint.Text = "服务器分配了空闲端口 " + p;
                    remoteHint.ForeColor = Color.FromArgb(21, 128, 61);
                }
            }
            catch (Exception ex) { remoteHint.Text = ex.Message; remoteHint.ForeColor = Color.FromArgb(185, 28, 28); }
            finally { autoBtn.Enabled = true; }
        }

        void Save()
        {
            dialogError.Text = "";
            int lp = ParsePort(localBox);
            int rp = ParsePort(remoteBox);
            if (lp <= 0 || lp > 65535) { dialogError.Text = "本地端口无效"; return; }
            if (rp < rangeLo || rp > rangeHi) { dialogError.Text = "公网端口必须在 " + rangeLo + "–" + rangeHi + " 之间"; return; }
            okBtn.Enabled = false;
            okBtn.Text = "正在保存…";
            try
            {
                Dictionary<string, object> body = new Dictionary<string, object>();
                if (protocol.SelectedIndex != 0) {
                    body["https"] = true;
                    body["public_name"] = publicName.Text.Trim();
                }
                if (protocol.SelectedIndex == 1) {
                    using (var picker = new OpenFileDialog()) {
                        picker.Title = "选择 HTTPS 证书链（PEM）";
                        picker.Filter = "证书文件|*.pem;*.crt;*.cer|所有文件|*.*";
                        if (picker.ShowDialog(this) != DialogResult.OK) return;
                        body["cert_file"] = picker.FileName;
                        picker.Title = "选择与证书匹配的 PEM 私钥";
                        picker.FileName = "";
                        picker.Filter = "私钥文件|*.pem;*.key|所有文件|*.*";
                        if (picker.ShowDialog(this) != DialogResult.OK) return;
                        body["key_file"] = picker.FileName;
                    }
                }
                body["local_port"] = lp;
                body["remote_port"] = rp;
                string profile = CoreApi.ServerID;
                var state = CoreApi.Call("POST", "/tunnels/add", body);
                if (draftProject != null) {
                    try {
                        string id = "";
                        foreach (var entry in J.Arr(state, "tunnels")) {
                            var tunnel = entry as Dictionary<string,object>;
                            if (J.I(tunnel,"remote_port") == rp) id = J.S(tunnel,"id");
                        }
                        draftProject.Save(LineProject.Location(profile,id));
                    } catch (Exception ex) {
                        MessageBox.Show(this, "通道已创建。请在线路卡片重新保存备注与项目。\r\n" + ex.Message, "线路设置");
                    }
                }
                DialogResult = DialogResult.OK;
                Close();
            }
            catch (Exception ex)
            {
                dialogError.Text = ex.Message;
            }
            finally {
                okBtn.Enabled = true;
                okBtn.Text = "保存并启动";
            }
        }
    }

    // ---------- 设置对话框 ----------
    class SettingsDialog : Form
    {
        TextBox hostBox, controlBox, panelBox;
        CheckBox autoStart;
        Label errLabel;

        public SettingsDialog(Dictionary<string, object> st)
        {
            Text = "设置";
            AutoScaleMode = AutoScaleMode.None;
            Font = new Font("Microsoft YaHei UI", 9F);
            BackColor = Appearance.Canvas;
            ClientSize = new Size(480, 448);
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = MinimizeBox = ShowInTaskbar = false;
            StartPosition = FormStartPosition.CenterParent;
            Caption(this, "设置", 18, true, 20, 12, 170, 36);
            var version = Caption(this, "CyanLink  " + ReleaseInfo.Version, 10, true, 225, 16, 235, 30);
            version.TextAlign = ContentAlignment.MiddleRight;
            version.ForeColor = Appearance.Secondary;

            var connection = Card(58, 204);
            Caption(connection, "服务器地址", 10, true, 16, 10, 400, 22);
            hostBox = Field(connection, "服务器地址", J.S(st,"server"), 16, 40, 408);
            Caption(connection, "控制端口", 9, false, 16, 81, 185, 20);
            Caption(connection, "面板端口", 9, false, 228, 81, 185, 20);
            controlBox = Field(connection, "控制端口", J.I(st,"control_port").ToString(), 16, 110, 196);
            panelBox = Field(connection, "面板端口", J.I(st,"panel_port").ToString(), 228, 110, 196);
            autoStart = new CheckBox { Text = "开机自动启动（最小化到托盘）", Checked = J.B(st,"auto_start") };
            autoStart.SetBounds(16,158,400,30);
            connection.Controls.Add(autoStart);
            connection.Enabled = st != null;

            var maintenance = Card(272, 72);
            Caption(maintenance, "客户端", 11, true, 16, 17, 95, 36);
            var update = ActionButton(maintenance, "检查更新", 118, 17, 112);
            update.Click += delegate {
                if (Confirm("检查客户端更新", "现在检查 CyanLink 的更新？"))
                    using (var form = new UpdateForm()) form.ShowDialog(this);
            };
            var uninstall = ActionButton(maintenance, "卸载本机客户端", 246, 17, 178);
            uninstall.ForeColor = Color.FromArgb(155,50,42);
            uninstall.BackColor = Color.FromArgb(252,239,237);
            uninstall.Click += delegate { UninstallClient(); };

            errLabel = Caption(this, st == null ? "核心尚未就绪，客户端维护功能可用。" :
                "更改服务器地址后需要重新授权。", 9, false, 22, 350, 436, 42);
            errLabel.ForeColor = Appearance.Secondary;
            var cancel = ActionButton(this, "取消", 250, 400, 92);
            cancel.DialogResult = DialogResult.Cancel;
            CancelButton = cancel;
            var history = ActionButton(this, "历史日志", 20, 400, 110);
            history.Click += delegate { using (var dialog = new HistoryDialog(CoreApi.ServerID)) dialog.ShowDialog(this); };
            var save = ActionButton(this, "保存", 352, 400, 108);
            save.ForeColor = Color.White;
            save.BackColor = Appearance.Teal;
            save.Enabled = st != null;
            save.Click += delegate { errLabel.ForeColor = Color.Firebrick; Save(autoStart.Checked); };
            Ui.ScaleForm(this, 480, 448);
        }

        Panel Card(int top, int height)
        {
            var panel = new Panel { BackColor = Color.White };
            panel.SetBounds(20, top, 440, height);
            Controls.Add(panel);
            Appearance.Round(panel, 16);
            return panel;
        }

        static Label Caption(Control parent, string text, float size, bool bold, int x, int y, int w, int h)
        {
            var label = Appearance.Caption(text, size, bold);
            label.SetBounds(x, y, w, h);
            parent.Controls.Add(label);
            return label;
        }

        static TextBox Field(Control parent, string name, string value, int x, int y, int width)
        {
            var box = new TextBox { AccessibleName = name, Text = value };
            box.SetBounds(x, y, width, 26);
            parent.Controls.Add(box);
            Appearance.WrapField(box);
            return box;
        }

        static Button ActionButton(Control parent, string text, int x, int y, int width)
        {
            var button = new SoftButton { Text = text };
            button.SetBounds(x, y, width, 36);
            parent.Controls.Add(button);
            return button;
        }

        bool Confirm(string title, string message)
        {
            return MessageBox.Show(this, message, title, MessageBoxButtons.YesNo,
                MessageBoxIcon.Question, MessageBoxDefaultButton.Button2) == DialogResult.Yes;
        }

        void UninstallClient()
        {
            if (!Confirm("卸载本机客户端", "继续打开卸载程序？完成卸载后，这台电脑的通道会断开。")) return;
            string directory = Path.GetDirectoryName(Application.ExecutablePath);
            string installed = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                "Programs", "CyanLink", ReleaseInfo.Version);
            if (!String.Equals(directory, installed, StringComparison.OrdinalIgnoreCase)) {
                MessageBox.Show(this, "当前是便携版。从托盘退出客户端后即可删除解压目录。", "卸载本机客户端");
                return;
            }
            try { Process.Start(Path.Combine(directory,"Uninstall.exe")); }
            catch (Exception ex) { MessageBox.Show(this, ex.Message, "无法打开卸载程序"); }
        }

        void Save(bool autoStartChecked)
        {
            errLabel.Text = "";
            string host = hostBox.Text.Trim();
            int cp, pp;
            if (host.Length == 0) { errLabel.Text = "请填写服务器地址"; return; }
            if (!int.TryParse(controlBox.Text.Trim(), out cp) || cp <= 0 || cp > 65535) { errLabel.Text = "控制端口无效"; return; }
            if (!int.TryParse(panelBox.Text.Trim(), out pp) || pp <= 0 || pp > 65535) { errLabel.Text = "面板端口无效"; return; }
            try
            {
                Dictionary<string, object> body = new Dictionary<string, object>();
                body["server_host"] = host;
                body["control_port"] = cp;
                body["panel_port"] = pp;
                CoreApi.Call("POST", "/config", body);

                Dictionary<string, object> ab = new Dictionary<string, object>();
                ab["enabled"] = autoStartChecked;
                CoreApi.Call("POST", "/autostart", ab);
                SetAutoStartRegistry(autoStartChecked);

                DialogResult = DialogResult.OK;
                Close();
            }
            catch (Exception ex)
            {
                errLabel.Text = ex.Message;
            }
        }

        static void SetAutoStartRegistry(bool enabled)
        {
            try
            {
                using (RegistryKey key = Registry.CurrentUser.OpenSubKey(
                    @"Software\Microsoft\Windows\CurrentVersion\Run", true))
                {
                    if (key == null) return;
                    if (enabled)
                        key.SetValue("CyanLink", "\"" + Application.ExecutablePath + "\" --minimized");
                    else
                        key.DeleteValue("CyanLink", false);
                }
            }
            catch { }
        }
    }

    static class JExt
    {
        public static bool AutoStartOf(Dictionary<string, object> st)
        {
            return J.B(st, "auto_start");
        }
    }
}
