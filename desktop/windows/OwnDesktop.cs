// Project OWN Desktop (Open Web Node, on your own PC).
//
// Runs Project OWN on this Windows PC, inside its own small Linux system
// (WSL), so you build sites locally with the same stack as your server:
// OpenLiteSpeed, PHP, MariaDB, Node.js, Python, the same panel. Sites open
// in your browser at NAME.localhost, with no hosts file to edit.
//
// Build: build.bat, with the C# compiler that ships with Windows (no SDK).
// Written in C# 5 so that compiler can build it.
//
// Licence: AGPL-3.0, like the rest of Project OWN.

using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Drawing.Imaging;
using System.IO;
using System.Net.NetworkInformation;
using System.Net.Sockets;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Windows.Forms;
using Microsoft.Win32;

[assembly: AssemblyTitle("Project OWN Desktop")]
[assembly: AssemblyDescription("Project OWN (Open Web Node) on this PC, for building sites locally")]
[assembly: AssemblyProduct("Project OWN")]
[assembly: AssemblyCopyright("Project OWN contributors, AGPL-3.0")]
[assembly: AssemblyVersion("0.14.0.0")]
[assembly: AssemblyFileVersion("0.14.0.0")]

namespace OwnDesktop
{
    static class Program
    {
        // OwnDesktop.exe                    open the window
        // OwnDesktop.exe --start            and start Project OWN (used after an update)
        // OwnDesktop.exe --tray             start in the tray (used when starting with Windows)
        // OwnDesktop.exe --leave            close the one that's open and leave its sites running (used before an update)
        // OwnDesktop.exe --make-icon FILE   write app.ico (used when building)
        [STAThread]
        static int Main(string[] args)
        {
            if (args.Length == 2 && args[0] == "--make-icon") { Icons.SaveIco(args[1]); return 0; }
            if (Array.IndexOf(args, "--leave") >= 0) { CloseOther(); return 0; }
            bool created;
            using (var one = new Mutex(true, "ProjectOWN.Desktop", out created))
            {
                if (!created)
                {
                    // One copy at a time: a second one has the first show its window.
                    Native.AllowSetForegroundWindow(-1);
                    try { EventWaitHandle.OpenExisting(ShowEvent).Set(); }
                    catch
                    {
                        MessageBox.Show("Project OWN Desktop is already running. Look for its icon next to the clock.",
                            "Project OWN Desktop", MessageBoxButtons.OK, MessageBoxIcon.Information);
                    }
                    return 0;
                }
                Native.UseSystemDpi();
                Application.EnableVisualStyles();
                Application.SetCompatibleTextRenderingDefault(false);
                using (var show = new EventWaitHandle(false, EventResetMode.AutoReset, ShowEvent))
                using (var leave = new EventWaitHandle(false, EventResetMode.AutoReset, LeaveEvent))
                using (var form = new MainForm(Array.IndexOf(args, "--tray") >= 0, Array.IndexOf(args, "--start") >= 0))
                {
                    ThreadPool.RegisterWaitForSingleObject(show, (s, late) => form.ShowAgain(), null, Timeout.Infinite, false);
                    ThreadPool.RegisterWaitForSingleObject(leave, (s, late) => form.StepAside(), null, Timeout.Infinite, true);
                    Application.ThreadException += (s, e) => form.Say("Something went wrong: " + e.Exception.Message);
                    Application.Run(form);
                }
            }
            return 0;
        }

        const string ShowEvent = "ProjectOWN.Desktop.Show", LeaveEvent = "ProjectOWN.Desktop.Leave";

        static void CloseOther()
        {
            try { EventWaitHandle.OpenExisting(LeaveEvent).Set(); }
            catch
            {
                // Before v0.32.0 it couldn't be asked. Ending it leaves its Linux up too.
                var self = Process.GetCurrentProcess();
                foreach (var p in Process.GetProcessesByName(self.ProcessName))
                    if (p.Id != self.Id) try { p.Kill(); } catch { }
            }
        }
    }

    // ------------------------------------------------------------------ WSL

    // Wsl runs wsl.exe and reads what it prints. WSL_UTF8=1 makes wsl.exe's
    // own messages UTF-8 too (they're UTF-16 otherwise).
    static class Wsl
    {
        public const string Distro = "ProjectOWN";
        public const int PanelPort = 8443;
        public const string InstallUrl = "https://zaimzamzuri.my/project-own/install";

        static ProcessStartInfo Info(string args)
        {
            var psi = new ProcessStartInfo("wsl.exe", args);
            psi.UseShellExecute = false;
            psi.CreateNoWindow = true;
            psi.RedirectStandardOutput = true;
            psi.RedirectStandardError = true;
            psi.RedirectStandardInput = true;
            psi.StandardOutputEncoding = Encoding.UTF8;
            psi.StandardErrorEncoding = Encoding.UTF8;
            psi.EnvironmentVariables["WSL_UTF8"] = "1";
            return psi;
        }

        // Run waits for wsl.exe and returns its exit code; each line it prints
        // goes to onLine (if given). input, if given, is sent to its stdin.
        public static int Run(string args, Action<string> onLine, string input)
        {
            try
            {
                using (var p = new Process())
                {
                    p.StartInfo = Info(args);
                    DataReceivedEventHandler h = (s, e) => { if (e.Data != null && onLine != null) onLine(Clean(e.Data)); };
                    p.OutputDataReceived += h;
                    p.ErrorDataReceived += h;
                    p.Start();
                    p.BeginOutputReadLine();
                    p.BeginErrorReadLine();
                    if (input != null) p.StandardInput.Write(input.Replace("\r\n", "\n"));
                    p.StandardInput.Close();
                    p.WaitForExit();
                    return p.ExitCode;
                }
            }
            catch (Exception e)
            {
                if (onLine != null) onLine("Couldn't run wsl.exe: " + e.Message);
                return -1;
            }
        }

        public static string Output(string args)
        {
            var sb = new StringBuilder();
            Run(args, l => sb.AppendLine(l), null);
            return sb.ToString();
        }

        // Terminal colours and stray NULs out, so the log stays readable.
        static string Clean(string s)
        {
            var sb = new StringBuilder(s.Length);
            for (int i = 0; i < s.Length; i++)
            {
                char c = s[i];
                if (c == '\u001b')
                {
                    while (i < s.Length && !char.IsLetter(s[i])) i++;
                    continue;
                }
                if (c != '\0' && c != '\r') sb.Append(c);
            }
            return sb.ToString();
        }

        public static bool Installed()
        {
            string sys = Environment.GetFolderPath(Environment.SpecialFolder.System);
            if (!File.Exists(Path.Combine(sys, "wsl.exe"))) return false;
            return Run("--status", null, null) == 0;
        }

        static bool Listed(string args)
        {
            foreach (var line in Output(args).Split('\n'))
                if (line.Trim().Equals(Distro, StringComparison.OrdinalIgnoreCase)) return true;
            return false;
        }

        public static bool Exists() { return Listed("--list --quiet"); }
        public static bool Running() { return Listed("--list --running --quiet"); }

        // Root inside our distribution, with the rest as a command line.
        public static string Root(string command) { return "-d " + Distro + " -u root -- " + command; }
    }

    // ------------------------------------------------------------------ the window

    class MainForm : Form
    {
        readonly Label title, sub, status, statusDot, hint;
        readonly Button setupBtn, openBtn, startBtn, folderBtn, shellBtn, themeBtn;
        readonly TickBox autostart, keepAwake;
        readonly LinkLabel hostLink, removeLink, help;
        readonly TableLayoutPanel page;
        readonly Panel logBox;
        readonly TextBox log;
        readonly ContextMenuStrip menu, themeMenu;
        readonly NotifyIcon tray;
        readonly ToolStripMenuItem trayStart;
        readonly System.Windows.Forms.Timer poll;
        Process keepAlive;
        volatile bool busy;
        readonly bool startHidden, startNow;
        bool toldAboutTray, quitting, leaving;
        Look look = Look.Now;
        Func<Look, Color> dot = l => l.Muted; // the status dot's colour, in the look of the moment

        public MainForm(bool hidden, bool start)
        {
            startHidden = hidden;
            startNow = start;
            Text = "Project OWN Desktop";
            Icon = Icons.MakeMultiSize();
            Font = new Font("Segoe UI", 9.75f);
            // Everything below sizes itself from the font, so it looks the
            // same at 100% or 175% display scaling.
            float k = Native.Scale(this);
            ClientSize = new Size((int)(660 * k), (int)(540 * k));
            MinimumSize = new Size((int)(560 * k), (int)(480 * k));
            StartPosition = FormStartPosition.CenterScreen;
            Padding = new Padding((int)(18 * k), (int)(12 * k), (int)(18 * k), (int)(12 * k));

            title = new Label { Text = "Project OWN Desktop", Font = new Font("Segoe UI Semibold", 17f), AutoSize = true, Margin = new Padding(0) };
            themeBtn = MakeButton("Theme", false);
            themeBtn.Padding = new Padding(6, 2, 6, 2);
            themeBtn.Margin = new Padding(0, (int)(3 * k), 0, 0);
            var head = new TableLayoutPanel { Dock = DockStyle.Fill, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, ColumnCount = 2, Margin = new Padding(0) };
            head.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            head.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
            head.Controls.Add(title);
            head.Controls.Add(themeBtn);
            sub = new Label
            {
                Text = "Open Web Node, on this PC: build sites with the same stack as your server, or host them from here, no Linux to install.",
                AutoSize = true, Margin = new Padding(2, 2, 0, (int)(10 * k)), MaximumSize = new Size((int)(600 * k), 0)
            };
            statusDot = new Label { Text = "●", AutoSize = true, Font = new Font("Segoe UI", 11f), Margin = new Padding(0, 0, 2, 0) };
            status = new Label { Text = "Checking…", AutoSize = true, Font = new Font("Segoe UI Semibold", 10.5f), Margin = new Padding(0, 1, 0, 0) };
            var statusRow = Flow(statusDot, status);
            hint = new Label { Text = "", AutoSize = true, MaximumSize = new Size((int)(600 * k), 0), Margin = new Padding(2, 0, 0, (int)(10 * k)) };

            setupBtn = MakeButton("Set up", true);
            openBtn = MakeButton("Open panel", true);
            startBtn = MakeButton("Start", false);
            folderBtn = MakeButton("Sites folder", false);
            shellBtn = MakeButton("Terminal", false);
            setupBtn.Click += (s, e) => RunBusy(Setup);
            openBtn.Click += (s, e) => RunBusy(OpenPanel);
            startBtn.Click += (s, e) => RunBusy(Running() ? (Action)Stop : StartAndWait);
            folderBtn.Click += (s, e) => OpenSitesFolder();
            shellBtn.Click += (s, e) => OpenTerminal();
            var buttons = Flow(setupBtn, openBtn, startBtn, folderBtn, shellBtn);
            buttons.Margin = new Padding((int)(4.6f * k), 0, 0, 0); // labels start their text a little in; the rest lines up with it

            autostart = new TickBox { Text = "Start with Windows (in the tray)", AutoSize = true, Checked = Autostart.On, Margin = new Padding((int)(4 * k), (int)(8 * k), (int)(18 * k), (int)(6 * k)) };
            autostart.CheckedChanged += (s, e) => Autostart.Set(autostart.Checked);
            keepAwake = new TickBox { Text = "Keep this PC awake while it runs (to host sites from it)", AutoSize = true, Checked = Hosting.KeepAwake, Margin = new Padding((int)(4 * k), (int)(8 * k), (int)(18 * k), (int)(6 * k)) };
            keepAwake.CheckedChanged += (s, e) => { Hosting.KeepAwake = keepAwake.Checked; RefreshStatus(); };
            hostLink = new LinkLabel { Text = "Host sites from this PC…", AutoSize = true, Margin = new Padding(2, (int)(10 * k), (int)(18 * k), 0) };
            hostLink.LinkClicked += (s, e) => ShowHosting();
            removeLink = new LinkLabel { Text = "Remove from this PC…", AutoSize = true, Margin = new Padding(0, (int)(10 * k), 0, 0) };
            removeLink.LinkClicked += (s, e) => Remove();
            var options = Flow(autostart, keepAwake, hostLink, removeLink);

            log = new TextBox
            {
                Multiline = true, ReadOnly = true, ScrollBars = ScrollBars.Vertical, WordWrap = true, Dock = DockStyle.Fill, BorderStyle = BorderStyle.None,
                Font = new Font("Cascadia Mono", 9f), AccessibleName = "What it's doing"
            };
            if (log.Font.Name != "Cascadia Mono") log.Font = new Font("Consolas", 9f);
            log.HandleCreated += (s, e) => Native.DarkScrollBar(log.Handle); // it's dark in both looks
            logBox = new Panel { Dock = DockStyle.Fill, Padding = new Padding((int)(10 * k), (int)(8 * k), (int)(2 * k), (int)(8 * k)), Margin = new Padding((int)(4.6f * k), (int)(4 * k), 0, (int)(8 * k)) };
            logBox.Controls.Add(log);

            help = new LinkLabel { Text = "Help and source: github.com/zaimzamzuri/project-own", AutoSize = true, Margin = new Padding(2, 0, 0, 0) };
            help.LinkClicked += (s, e) => Open("https://github.com/zaimzamzuri/project-own");

            page = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 1 };
            page.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            foreach (Control c in new Control[] { head, sub, statusRow, hint, buttons, options, logBox, help })
            {
                page.RowStyles.Add(c == logBox ? new RowStyle(SizeType.Percent, 100) : new RowStyle(SizeType.AutoSize));
                page.Controls.Add(c);
            }
            Controls.Add(page);

            themeMenu = new ContextMenuStrip();
            foreach (var t in new[] { new[] { "", "Automatic (follows Windows)" }, new[] { "light", "Light" }, new[] { "dark", "Dark" } })
            {
                string choice = t[0];
                themeMenu.Items.Add(new ToolStripMenuItem(t[1], null, (s, e) => { Look.Choice = choice; ApplyLook(); }) { Tag = choice });
            }
            themeBtn.Click += (s, e) => themeMenu.Show(themeBtn, new Point(0, themeBtn.Height));

            menu = new ContextMenuStrip();
            menu.Items.Add("Open panel", null, (s, e) => RunBusy(OpenPanel));
            trayStart = new ToolStripMenuItem("Start", null, (s, e) => RunBusy(Running() ? (Action)Stop : StartAndWait));
            menu.Items.Add(trayStart);
            menu.Items.Add("Sites folder", null, (s, e) => OpenSitesFolder());
            menu.Items.Add("Show window", null, (s, e) => ShowWindow());
            menu.Items.Add(new ToolStripSeparator());
            menu.Items.Add("Quit (stops Project OWN)", null, (s, e) => Quit());
            tray = new NotifyIcon { Icon = Icon, Text = "Project OWN Desktop", ContextMenuStrip = menu, Visible = true };
            tray.DoubleClick += (s, e) => ShowWindow();

            poll = new System.Windows.Forms.Timer { Interval = 4000 };
            poll.Tick += (s, e) => { if (!busy) RefreshStatus(); };

            ApplyLook();
            Say("Project OWN Desktop " + new Version(Application.ProductVersion).ToString(3) + ". Project OWN stands for Open Web Node.");
        }

        // ApplyLook gives everything the colours of the look that's on.
        void ApplyLook()
        {
            look = Look.Now;
            BackColor = page.BackColor = look.Paper;
            ForeColor = look.Ink;
            sub.ForeColor = hint.ForeColor = look.Muted;
            statusDot.ForeColor = dot(look);
            foreach (var b in new[] { setupBtn, openBtn }) Dress(b, true, look);
            foreach (var b in new[] { startBtn, folderBtn, shellBtn, themeBtn }) Dress(b, false, look);
            foreach (var t in new[] { autostart, keepAwake }) { t.Look = look; t.Invalidate(); }
            foreach (var l in new[] { hostLink, removeLink, help })
            {
                l.LinkColor = l.VisitedLinkColor = l == removeLink ? look.Muted : look.Link;
                l.ActiveLinkColor = look.Ink;
            }
            logBox.BackColor = log.BackColor = look.Log;
            log.ForeColor = look.LogInk;
            menu.Renderer = themeMenu.Renderer = new MenuLook(look);
            string choice = Look.Choice;
            foreach (ToolStripMenuItem i in themeMenu.Items) i.Checked = (string)i.Tag == choice;
            themeBtn.Text = "Theme: " + (choice == "light" ? "Light" : choice == "dark" ? "Dark" : "Automatic") + " ▾";
            if (IsHandleCreated) Native.DarkTitle(Handle, look.Dark);
        }

        protected override void OnHandleCreated(EventArgs e)
        {
            base.OnHandleCreated(e);
            Native.DarkTitle(Handle, look.Dark);
        }

        protected override void WndProc(ref Message m)
        {
            base.WndProc(ref m);
            // Windows switched between light and dark, or to high contrast.
            if (m.Msg == 0x001A && page != null && (m.LParam == IntPtr.Zero || Marshal.PtrToStringUni(m.LParam) == "ImmersiveColorSet")) BeginInvoke((Action)ApplyLook);
        }

        static FlowLayoutPanel Flow(params Control[] items)
        {
            var f = new FlowLayoutPanel { AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, WrapContents = true, Margin = new Padding(0), Padding = new Padding(0) };
            f.Controls.AddRange(items);
            return f;
        }

        internal static Button MakeButton(string text, bool primary)
        {
            var b = new PushButton
            {
                Text = text, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, FlatStyle = FlatStyle.Flat, Cursor = Cursors.Hand,
                Padding = new Padding(10, 5, 10, 5), Margin = new Padding(0, 0, 8, 4)
            };
            if (primary) b.Font = new Font("Segoe UI Semibold", 9.75f);
            return b;
        }

        internal static void Dress(Button b, bool primary, Look look)
        {
            ((PushButton)b).Look = look;
            b.BackColor = primary ? look.Signal : look.Card;
            b.ForeColor = primary ? look.OnSignal : look.Ink;
            b.FlatAppearance.BorderColor = primary ? look.Signal : look.Line;
            b.FlatAppearance.MouseOverBackColor = b.FlatAppearance.MouseDownBackColor = primary ? look.SignalOver : look.Over;
        }

        protected override void OnShown(EventArgs e)
        {
            base.OnShown(e);
            if (startHidden) Hide();
            RunBusy(() =>
            {
                RefreshStatus();
                // Starting with Windows, or after an update: bring Project OWN up too.
                if ((startHidden || startNow) && Wsl.Exists() && File.Exists(Marker)) StartAndWait();
            });
            poll.Start();
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            if (!quitting && e.CloseReason == CloseReason.UserClosing && Running())
            {
                e.Cancel = true;
                Hide();
                if (!toldAboutTray)
                {
                    toldAboutTray = true;
                    tray.ShowBalloonTip(4000, "Still running", "Project OWN keeps running in the tray. Right-click its icon to quit.", ToolTipIcon.Info);
                }
                return;
            }
            if (!leaving) StopKeepAlive();
            Native.KeepAwake(false);
            tray.Visible = false;
            base.OnFormClosing(e);
        }

        void ShowWindow() { Show(); WindowState = FormWindowState.Normal; Activate(); }

        public void ShowAgain() { Ui(ShowWindow); }

        // StepAside closes the app for an update, with Linux and the sites left running; the next one takes over.
        public void StepAside() { Ui(() => { leaving = quitting = true; Close(); }); }

        // ShowHosting says how an old laptop or a spare PC hosts sites with
        // Project OWN, with no router settings and nothing to format.
        void ShowHosting()
        {
            Ask("Host sites from this PC",
                "This PC can host your sites for the whole internet, as it is: no need to wipe it for Linux, and no router settings.\n\n" +
                "1. Tick Start with Windows and Keep this PC awake, and keep it plugged in.\n\n" +
                "2. In the panel, add each site with its own domain.\n\n" +
                "3. On the panel's Remote access page, install Cloudflare Tunnel and connect it (your domain's DNS at Cloudflare, a free account). " +
                "Visitors reach your sites through Cloudflare, which gives them a certificate; this PC opens the connection itself, so nothing is opened on your router.\n\n" +
                "The panel stays on this PC only: nobody on the internet can reach it.\n\n" +
                "Good to know: closing a laptop's lid still puts it to sleep unless Windows' power options say \"Do nothing\"; " +
                "Windows Update restarts it now and then, and Project OWN comes back once you sign in. Step by step, with pictures: the Remote access page of the docs.",
                "OK", null, false);
        }

        // Ask waits for an answer, from any thread; true is the first button.
        bool Ask(string heading, string text, string yes, string no, bool danger)
        {
            if (InvokeRequired) return (bool)Invoke(new Func<bool>(() => Ask(heading, text, yes, no, danger)));
            using (var q = new Question(look, Icon, heading, text, yes, no, danger))
            {
                if (!Visible) q.StartPosition = FormStartPosition.CenterScreen;
                return q.ShowDialog(Visible ? this : null) == DialogResult.OK;
            }
        }

        void Quit()
        {
            quitting = true;
            RunBusy(() => { Stop(); Ui(Close); });
        }

        // ---- state

        // Marker says setup finished on this PC (the distribution alone may be half set up).
        internal static string Marker
        {
            get
            {
                string dir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "ProjectOWN");
                Directory.CreateDirectory(dir);
                return Path.Combine(dir, "desktop-ready");
            }
        }

        bool Running() { return keepAlive != null && !keepAlive.HasExited; }

        void RefreshStatus()
        {
            bool wsl = Wsl.Installed();
            bool exists = wsl && Wsl.Exists();
            bool ready = exists && File.Exists(Marker);
            bool up = ready && Running() && PanelAnswers();
            Ui(() =>
            {
                Native.KeepAwake(keepAwake.Checked && Running());
                setupBtn.Visible = !ready;
                openBtn.Visible = ready;
                startBtn.Enabled = folderBtn.Enabled = shellBtn.Enabled = ready;
                startBtn.Text = Running() ? "Stop" : "Start";
                trayStart.Text = Running() ? "Stop" : "Start";
                if (!wsl) SetStatus(l => l.Muted, "Not set up yet", "Windows needs WSL (its built-in Linux) first. Set up adds it; Windows then restarts once.");
                else if (!ready) SetStatus(l => l.Muted, "Not set up yet", "Set up downloads Debian into WSL and installs Project OWN there. It takes a few minutes.");
                else if (up) SetStatus(l => l.Good, "Running", "Panel at http://localhost:" + Wsl.PanelPort + " · sites at http://NAME.localhost");
                else if (Running()) SetStatus(l => l.Link, "Starting…", "Waiting for the panel to answer.");
                else SetStatus(l => l.Muted, "Stopped", "Start it to work on your sites. It uses memory only while running.");
            });
        }

        void SetStatus(Func<Look, Color> colour, string text, string more)
        {
            dot = colour;
            statusDot.ForeColor = dot(look);
            status.Text = text;
            hint.Text = more;
            tray.Text = "Project OWN Desktop: " + text;
        }

        static bool PanelAnswers()
        {
            try
            {
                using (var c = new TcpClient())
                {
                    var ar = c.BeginConnect("127.0.0.1", Wsl.PanelPort, null, null);
                    if (!ar.AsyncWaitHandle.WaitOne(800)) return false;
                    c.EndConnect(ar);
                    return true;
                }
            }
            catch { return false; }
        }

        // ---- actions (each runs off the UI thread)

        void RunBusy(Action work)
        {
            if (busy) return;
            busy = true;
            Ui(() => { UseWaitCursor = true; foreach (var b in new[] { setupBtn, openBtn, startBtn }) b.Enabled = false; });
            new Thread(() =>
            {
                try { work(); }
                catch (Exception e) { Say("Something went wrong: " + e.Message); }
                finally
                {
                    busy = false;
                    Ui(() => { UseWaitCursor = false; setupBtn.Enabled = openBtn.Enabled = true; });
                    RefreshStatus();
                }
            }) { IsBackground = true }.Start();
        }

        void Setup()
        {
            if (!Wsl.Installed())
            {
                if (!Ask("Turn on WSL?",
                    "Project OWN runs in WSL, the Linux that's built into Windows. It isn't turned on yet.\n\n" +
                    "Windows asks for permission, and you'll need to restart the PC once. Then open Project OWN Desktop again.",
                    "Turn on WSL", "Cancel", false)) return;
                try
                {
                    var psi = new ProcessStartInfo("wsl.exe", "--install --no-distribution") { UseShellExecute = true, Verb = "runas" };
                    Process.Start(psi).WaitForExit();
                    Say("WSL is being turned on. Restart Windows, then open Project OWN Desktop again.");
                }
                catch (Exception e) { Say("WSL wasn't turned on: " + e.Message); }
                return;
            }
            WarnAboutPorts();
            if (!Wsl.Exists())
            {
                Say("Downloading Debian from Microsoft's WSL catalogue (about 150 MB)…");
                Wsl.Run("--install Debian --name " + Wsl.Distro + " --no-launch --web-download", Say, null);
                if (!Wsl.Exists()) { Say("Debian didn't install. The lines above say why."); return; }
            }
            Say("Turning on systemd in it (Project OWN's services need it)…");
            Wsl.Run(Wsl.Root("sh -s"), Say,
                "printf '[boot]\\nsystemd=true\\n\\n[user]\\ndefault=root\\n\\n[interop]\\nappendWindowsPath=false\\n' > /etc/wsl.conf\n");
            Wsl.Run("--terminate " + Wsl.Distro, null, null);
            StartKeepAlive();
            Wsl.Run(Wsl.Root("systemctl is-system-running --wait"), null, null);
            Say("Installing Project OWN (the same installer as on a server, in desktop mode)…");
            // For developers: OWN_DESKTOP_INSTALLER and OWN_DESKTOP_BINARY (Linux
            // paths, such as /mnt/c/...) install a local build instead of the release.
            string installer = Environment.GetEnvironmentVariable("OWN_DESKTOP_INSTALLER");
            string binary = Environment.GetEnvironmentVariable("OWN_DESKTOP_BINARY");
            string run = string.IsNullOrEmpty(installer) || string.IsNullOrEmpty(binary)
                ? "curl -fsSL " + Wsl.InstallUrl + " | bash -s -- --desktop\n"
                : "bash '" + installer.Replace("'", "") + "' --desktop '--binary=" + binary.Replace("'", "") + "'\n";
            int code = Wsl.Run(Wsl.Root("bash -s"), Say,
                "set -e\nexport DEBIAN_FRONTEND=noninteractive\n" +
                "apt-get update -q >/dev/null\napt-get install -y -q curl ca-certificates >/dev/null\n" + run);
            if (code != 0) { Say("The install stopped. The lines above say why; Set up tries again from where it stopped."); return; }
            File.WriteAllText(Marker, DateTime.UtcNow.ToString("o"));
            Say("Project OWN is ready. Opening the panel…");
            OpenPanel();
        }

        // OpenPanel signs you in with a one-time link: on your own PC, the
        // panel only listens on localhost, and you've already proven you can
        // run commands as root in it.
        void OpenPanel()
        {
            if (!Running()) StartAndWait();
            var lines = new List<string>();
            // The owner is named after your Windows account the first time.
            var name = new StringBuilder();
            foreach (char ch in Environment.UserName.ToLowerInvariant())
                if ((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) name.Append(ch);
            Wsl.Run(Wsl.Root("own desktop-link " + (name.Length >= 3 ? name.ToString() : "owner")), l => lines.Add(l), null);
            foreach (var l in lines)
            {
                string t = l.Trim();
                if (!t.StartsWith("http://localhost:") && !t.StartsWith("https://localhost:")) continue;
                // For automated tests: print the link instead of opening a browser.
                if (Environment.GetEnvironmentVariable("OWN_DESKTOP_NO_BROWSER") == "1") Say("Sign-in link: " + t);
                else Open(t);
                return;
            }
            Say("The panel didn't give a sign-in link:");
            foreach (var l in lines) Say("  " + l);
        }

        void StartAndWait()
        {
            WarnAboutPorts();
            StartKeepAlive();
            Say("Starting Project OWN…");
            for (int i = 0; i < 90 && !PanelAnswers(); i++) Thread.Sleep(1000);
            Say(PanelAnswers() ? "Running. Panel at http://localhost:" + Wsl.PanelPort + "; sites at http://NAME.localhost." : "The panel didn't answer yet; it may still be starting.");
        }

        void Stop()
        {
            StopKeepAlive();
            Wsl.Run("--terminate " + Wsl.Distro, null, null);
            Say("Stopped. Your sites and data stay where they are.");
        }

        // WSL stops a distribution once nothing is attached to it, so a quiet
        // process keeps Project OWN up while it's meant to be running.
        void StartKeepAlive()
        {
            if (Running()) return;
            var psi = new ProcessStartInfo("wsl.exe", Wsl.Root("sleep infinity")) { UseShellExecute = false, CreateNoWindow = true };
            keepAlive = Process.Start(psi);
        }

        void StopKeepAlive()
        {
            try { if (Running()) keepAlive.Kill(); } catch { }
            keepAlive = null;
        }

        // Port 80 and 443 reach Project OWN through WSL only when nothing on
        // Windows uses them first, such as another local web server or IIS.
        void WarnAboutPorts()
        {
            // netstat names the process behind each listening port; wslrelay is
            // WSL passing a port on from Linux, which is fine.
            var holders = new Dictionary<int, string>();
            try
            {
                var psi = new ProcessStartInfo("netstat.exe", "-ano -p TCP") { UseShellExecute = false, CreateNoWindow = true, RedirectStandardOutput = true };
                using (var p = Process.Start(psi))
                {
                    string all = p.StandardOutput.ReadToEnd();
                    p.WaitForExit(5000);
                    foreach (var line in all.Split('\n'))
                    {
                        var f = line.Split(new[] { ' ', '\t', '\r' }, StringSplitOptions.RemoveEmptyEntries);
                        if (f.Length < 5 || f[3] != "LISTENING") continue;
                        int colon = f[1].LastIndexOf(':');
                        int port, pid;
                        if (colon < 0 || !int.TryParse(f[1].Substring(colon + 1), out port) || !int.TryParse(f[4], out pid)) continue;
                        if (port != 80 && port != 443 || holders.ContainsKey(port)) continue;
                        string name = "another program";
                        try { name = Process.GetProcessById(pid).ProcessName; } catch { }
                        if (!name.Equals("wslrelay", StringComparison.OrdinalIgnoreCase)) holders[port] = name;
                    }
                }
            }
            catch { return; }
            foreach (var kv in holders)
                Say("Note: " + kv.Value + " on Windows uses port " + kv.Key + " (other local web servers and IIS do). " +
                    "Stop it, or sites won't open at " + (kv.Key == 80 ? "http" : "https") + "://NAME.localhost. The panel still works.");
        }

        void OpenSitesFolder()
        {
            // With the file manager this person has chosen, which may not be Explorer.
            string sites = @"\\wsl.localhost\" + Wsl.Distro + @"\srv\own\sites";
            try { Process.Start(new ProcessStartInfo(sites) { UseShellExecute = true }); return; } catch { }
            try { Process.Start("explorer.exe", sites); }
            catch (Exception e) { Say("Couldn't open the sites folder: " + e.Message); }
        }

        void OpenTerminal()
        {
            try { Process.Start(new ProcessStartInfo("wsl.exe", "-d " + Wsl.Distro + " -u root --cd /srv/own/sites") { UseShellExecute = true }); }
            catch (Exception e) { Say("Couldn't open a terminal: " + e.Message); }
        }

        void Remove()
        {
            if (!Ask("Remove Project OWN from this PC?", "This deletes its Linux system with every site, database and file in it. It can't be undone.", "Continue", "Cancel", true)) return;
            if (!Ask("Really delete every site and database in Project OWN Desktop?", "There's no way to get them back afterwards, unless you have a backup elsewhere.", "Delete everything", "Cancel", true)) return;
            RunBusy(() =>
            {
                StopKeepAlive();
                Wsl.Run("--terminate " + Wsl.Distro, null, null);
                var said = new List<string>();
                if (Wsl.Run("--unregister " + Wsl.Distro, l => said.Add(l), null) != 0)
                {
                    Say("Windows couldn't remove it:");
                    foreach (var l in said) Say("  " + l);
                    return;
                }
                try { File.Delete(Marker); } catch { }
                Autostart.Set(false);
                Ui(() => autostart.Checked = false);
                Say("Removed. Set up starts again from scratch.");
            });
        }

        // ---- helpers

        internal void Say(string line)
        {
            Ui(() =>
            {
                if (log.TextLength > 200000) log.Text = log.Text.Substring(100000);
                log.AppendText((log.TextLength > 0 ? Environment.NewLine : "") + line);
            });
        }

        void Ui(Action a)
        {
            if (IsDisposed) return;
            if (InvokeRequired) { try { BeginInvoke(a); } catch (InvalidOperationException) { } }
            else a();
        }

        void Open(string url)
        {
            try { Process.Start(new ProcessStartInfo(url) { UseShellExecute = true }); }
            catch (Exception e) { Say("Couldn't open " + url + ": " + e.Message); }
        }
    }

    // ------------------------------------------------------------------ light and dark

    // Look is the window's colours: the same as the website's, the panel's
    // and the Mac app's. Automatic follows Windows; a choice is remembered in
    // the same folder as the setup marker.
    class Look
    {
        public Color Paper, Card, Over, Ink, Muted, Grey, Line, Signal, SignalOver, OnSignal, Link, Good, Log, LogInk;
        public bool Dark;

        static Color Rgb(int v) { return Color.FromArgb(v >> 16 & 255, v >> 8 & 255, v & 255); }

        static readonly Look Day = new Look
        {
            Paper = Rgb(0xF2EFE7), Card = Rgb(0xFBFAF6), Over = Rgb(0xE6E1D3), Ink = Rgb(0x16150F), Muted = Rgb(0x5F5B50), Grey = Rgb(0x7F796B), Line = Rgb(0xC3BBA8),
            Signal = Rgb(0xC4381E), SignalOver = Rgb(0xA92E17), OnSignal = Color.White, Link = Rgb(0xB5341B), Good = Rgb(0x1F6B3D), Log = Rgb(0x16150F), LogInk = Rgb(0xECE8DD)
        };
        static readonly Look Night = new Look
        {
            Paper = Rgb(0x1B1A14), Card = Rgb(0x2B2921), Over = Rgb(0x3A372D), Ink = Rgb(0xF2EFE7), Muted = Rgb(0xB4AE9E), Grey = Rgb(0x9A9484), Line = Rgb(0x6E6957),
            Signal = Rgb(0xC8412A), SignalOver = Rgb(0xB5341B), OnSignal = Color.White, Link = Rgb(0xFF7A5F), Good = Rgb(0x6FCF97), Log = Rgb(0x100F0B), LogInk = Rgb(0xECE8DD),
            Dark = true
        };

        // Choice is "light", "dark", or "" to follow Windows.
        public static string Choice
        {
            get
            {
                try { string c = File.ReadAllText(File_).Trim(); return c == "light" || c == "dark" ? c : ""; }
                catch (IOException) { return ""; }
            }
            set
            {
                try { if (value == "") File.Delete(File_); else File.WriteAllText(File_, value); }
                catch (IOException) { }
            }
        }

        static string File_ { get { return Path.Combine(Path.GetDirectoryName(MainForm.Marker), "theme"); } }

        public static Look Now
        {
            get
            {
                if (SystemInformation.HighContrast)
                    return new Look
                    {
                        Paper = SystemColors.Window, Card = SystemColors.Window, Over = SystemColors.Window, Ink = SystemColors.WindowText, Muted = SystemColors.WindowText,
                        Grey = SystemColors.GrayText, Line = SystemColors.WindowText, Signal = SystemColors.Highlight, SignalOver = SystemColors.Highlight, OnSignal = SystemColors.HighlightText,
                        Link = SystemColors.HotTrack, Good = SystemColors.WindowText, Log = SystemColors.Window, LogInk = SystemColors.WindowText,
                        Dark = SystemColors.Window.GetBrightness() < 0.5f
                    };
                string c = Choice;
                return c == "dark" || c == "" && WindowsIsDark ? Night : Day;
            }
        }

        static bool WindowsIsDark
        {
            get
            {
                object light = Registry.GetValue(@"HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize", "AppsUseLightTheme", 1);
                return light is int && (int)light == 0;
            }
        }
    }

    // PushButton draws itself while it's greyed out: Windows' own way can't be
    // read on a dark window.
    class PushButton : Button
    {
        public Look Look;

        protected override void OnPaint(PaintEventArgs e)
        {
            if (Enabled || Look == null) { base.OnPaint(e); return; }
            e.Graphics.Clear(Look.Card);
            using (var line = new Pen(Look.Line)) e.Graphics.DrawRectangle(line, 0, 0, Width - 1, Height - 1);
            TextRenderer.DrawText(e.Graphics, Text, Font, ClientRectangle, Look.Grey, TextFormatFlags.HorizontalCenter | TextFormatFlags.VerticalCenter | TextFormatFlags.SingleLine);
        }
    }

    // TickBox is a tick box in the window's colours; Windows draws its own
    // for light windows only.
    class TickBox : CheckBox
    {
        public Look Look = Look.Now;
        bool over;

        public TickBox() { SetStyle(ControlStyles.OptimizedDoubleBuffer | ControlStyles.AllPaintingInWmPaint | ControlStyles.UserPaint, true); }

        float K { get { return Dpi / 96f; } }
        float dpi;
        float Dpi { get { if (dpi == 0) using (var g = CreateGraphics()) dpi = g.DpiX; return dpi; } }

        public override Size GetPreferredSize(Size proposed)
        {
            var t = TextRenderer.MeasureText(Text, Font);
            return new Size((int)(24 * K) + t.Width, Math.Max(t.Height, (int)(18 * K)));
        }

        protected override void OnMouseEnter(EventArgs e) { over = true; Invalidate(); base.OnMouseEnter(e); }
        protected override void OnMouseLeave(EventArgs e) { over = false; Invalidate(); base.OnMouseLeave(e); }

        protected override void OnPaint(PaintEventArgs e)
        {
            var g = e.Graphics;
            g.Clear(Look.Paper);
            g.SmoothingMode = SmoothingMode.AntiAlias;
            float s = 15 * K, y = (Height - s) / 2f;
            using (var box = Icons.Rounded(new RectangleF(1, y, s, s), 3 * K))
            using (var fill = new SolidBrush(Checked ? Look.Signal : Look.Card))
            using (var edge = new Pen(Checked ? Look.Signal : over ? Look.Ink : Look.Muted, K))
            {
                g.FillPath(fill, box);
                g.DrawPath(edge, box);
            }
            if (Checked)
                using (var tick = new Pen(Look.OnSignal, 1.9f * K) { StartCap = LineCap.Round, EndCap = LineCap.Round, LineJoin = LineJoin.Round })
                    g.DrawLines(tick, new[] { new PointF(1 + s * .25f, y + s * .53f), new PointF(1 + s * .43f, y + s * .71f), new PointF(1 + s * .77f, y + s * .31f) });
            var at = new Rectangle((int)(21 * K), 0, Width - (int)(21 * K), Height);
            TextRenderer.DrawText(g, Text, Font, at, Look.Ink, TextFormatFlags.VerticalCenter | TextFormatFlags.Left);
            if (Focused && ShowFocusCues)
                using (var ring = new Pen(Look.Ink, 1) { DashStyle = DashStyle.Dot }) { g.SmoothingMode = SmoothingMode.None; g.DrawRectangle(ring, at.X, at.Y, at.Width - 1, at.Height - 1); }
        }
    }

    // MenuLook draws the menus in the window's colours.
    class MenuLook : ToolStripProfessionalRenderer
    {
        readonly Look look;

        public MenuLook(Look l) : base(new Colours(l)) { look = l; RoundedEdges = false; }

        protected override void OnRenderItemText(ToolStripItemTextRenderEventArgs e) { e.TextColor = look.Ink; base.OnRenderItemText(e); }

        protected override void OnRenderItemCheck(ToolStripItemImageRenderEventArgs e)
        {
            var r = e.ImageRectangle;
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            using (var tick = new Pen(look.Link, r.Width / 8f) { StartCap = LineCap.Round, EndCap = LineCap.Round, LineJoin = LineJoin.Round })
                e.Graphics.DrawLines(tick, new[] { new PointF(r.X + r.Width * .2f, r.Y + r.Height * .55f), new PointF(r.X + r.Width * .42f, r.Y + r.Height * .75f), new PointF(r.X + r.Width * .82f, r.Y + r.Height * .28f) });
        }

        class Colours : ProfessionalColorTable
        {
            readonly Look l;
            public Colours(Look look) { l = look; UseSystemColors = false; }
            public override Color ToolStripDropDownBackground { get { return l.Card; } }
            public override Color ImageMarginGradientBegin { get { return l.Card; } }
            public override Color ImageMarginGradientMiddle { get { return l.Card; } }
            public override Color ImageMarginGradientEnd { get { return l.Card; } }
            public override Color MenuBorder { get { return l.Line; } }
            public override Color MenuItemBorder { get { return l.Line; } }
            public override Color MenuItemSelected { get { return l.Over; } }
            public override Color SeparatorDark { get { return l.Line; } }
            public override Color SeparatorLight { get { return l.Card; } }
        }
    }

    // Question is a message with one or two buttons, in the window's look
    // (Windows' own message boxes are always light). With danger, the first
    // button isn't the one Enter presses.
    class Question : Form
    {
        public Question(Look look, Icon icon, string heading, string text, string yes, string no, bool danger)
        {
            Text = "Project OWN Desktop";
            Icon = icon;
            Font = new Font("Segoe UI", 9.75f);
            BackColor = look.Paper;
            ForeColor = look.Ink;
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = MinimizeBox = ShowInTaskbar = false;
            StartPosition = FormStartPosition.CenterParent;
            AutoSize = true;
            AutoSizeMode = AutoSizeMode.GrowAndShrink;
            float k = Native.Scale(this);
            Padding = new Padding((int)(20 * k), (int)(16 * k), (int)(20 * k), (int)(14 * k));
            var wide = new Size((int)(470 * k), 0);
            var page = new TableLayoutPanel { AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, ColumnCount = 1, Dock = DockStyle.Fill };
            page.Controls.Add(new Label { Text = heading, Font = new Font("Segoe UI Semibold", 12.5f), AutoSize = true, MaximumSize = wide, Margin = new Padding(0, 0, 0, (int)(8 * k)) });
            page.Controls.Add(new Label { Text = text, AutoSize = true, MaximumSize = wide, Margin = new Padding(0, 0, 0, (int)(16 * k)), UseMnemonic = false });
            var row = new FlowLayoutPanel { AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, Anchor = AnchorStyles.Right, Margin = new Padding(0) };
            var first = MainForm.MakeButton(yes, true);
            first.DialogResult = DialogResult.OK;
            MainForm.Dress(first, true, look);
            row.Controls.Add(first);
            AcceptButton = CancelButton = first;
            if (no != null)
            {
                var second = MainForm.MakeButton(no, false);
                second.DialogResult = DialogResult.Cancel;
                second.Margin = new Padding(0, 0, 0, 4);
                MainForm.Dress(second, false, look);
                row.Controls.Add(second);
                CancelButton = second;
                if (danger) { AcceptButton = second; Shown += (s, e) => second.Select(); }
            }
            page.Controls.Add(row);
            Controls.Add(page);
            Load += (s, e) => Native.DarkTitle(Handle, look.Dark);
        }
    }

    // ------------------------------------------------------------------ start with Windows

    // Hosting: keeping this PC awake while Project OWN runs, remembered in
    // the same folder as the setup marker.
    static class Hosting
    {
        static string File_
        {
            get
            {
                string dir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "ProjectOWN");
                Directory.CreateDirectory(dir);
                return Path.Combine(dir, "keep-awake");
            }
        }

        public static bool KeepAwake
        {
            get { return File.Exists(File_); }
            set
            {
                try { if (value) File.WriteAllText(File_, "on"); else if (File.Exists(File_)) File.Delete(File_); }
                catch (IOException) { }
            }
        }
    }

    static class Autostart
    {
        const string Key = @"Software\Microsoft\Windows\CurrentVersion\Run", Name = "Project OWN Desktop";

        public static bool On
        {
            get { using (var k = Registry.CurrentUser.OpenSubKey(Key)) return k != null && k.GetValue(Name) != null; }
        }

        public static void Set(bool on)
        {
            using (var k = Registry.CurrentUser.CreateSubKey(Key))
            {
                if (on) k.SetValue(Name, "\"" + Application.ExecutablePath + "\" --tray");
                else if (k.GetValue(Name) != null) k.DeleteValue(Name);
            }
        }
    }

    // ------------------------------------------------------------------ the icon

    // The Project OWN mark: an ink square, a signal-red ring open towards the
    // top-right corner, and a wireframe globe leaving it, drawn at any size
    // (the same shapes as icon.svg).
    static class Icons
    {
        static readonly int[] IcoSizes = { 16, 20, 24, 32, 40, 48, 64 };

        static Bitmap Render(int size)
        {
            var bmp = new Bitmap(size, size, PixelFormat.Format32bppArgb);
            using (var g = Graphics.FromImage(bmp))
            {
                g.SmoothingMode = SmoothingMode.AntiAlias;
                g.Clear(Color.Transparent);
                g.ScaleTransform(size / 32f, size / 32f);
                using (var body = Rounded(new RectangleF(1, 1, 30, 30), 8))
                using (var bg = new SolidBrush(Color.FromArgb(22, 21, 15)))
                    g.FillPath(bg, body);
                using (var ring = new Pen(Color.FromArgb(226, 73, 47), 3.8f) { StartCap = LineCap.Round, EndCap = LineCap.Round })
                    g.DrawArc(ring, 8, 8, 16, 16, -3, 276);
                var paper = Color.FromArgb(242, 239, 231);
                using (var outline = new Pen(paper, 0.8f))
                    g.DrawEllipse(outline, 23.07f - 3.3f, 8.93f - 3.3f, 6.6f, 6.6f);
                using (var mesh = new Pen(paper, 0.5f) { StartCap = LineCap.Round, EndCap = LineCap.Round })
                {
                    g.DrawEllipse(mesh, 23.07f - 1.4f, 8.93f - 3.3f, 2.8f, 6.6f);
                    g.DrawLine(mesh, 19.77f, 8.93f, 26.37f, 8.93f);
                    g.DrawLine(mesh, 20.24f, 7.23f, 25.9f, 7.23f);
                    g.DrawLine(mesh, 20.24f, 10.63f, 25.9f, 10.63f);
                }
            }
            return bmp;
        }

        public static Icon MakeMultiSize() { return new Icon(new MemoryStream(BuildIco(false))); }

        public static void SaveIco(string path) { File.WriteAllBytes(path, BuildIco(true)); }

        static byte[] BuildIco(bool withLargePng)
        {
            var images = new List<byte[]>();
            var sizes = new List<int>();
            foreach (int s in IcoSizes)
            {
                using (var bmp = Render(s)) images.Add(ToDib(bmp));
                sizes.Add(s);
            }
            if (withLargePng)
            {
                using (var bmp = Render(256))
                using (var ms = new MemoryStream())
                {
                    bmp.Save(ms, ImageFormat.Png);
                    images.Add(ms.ToArray());
                    sizes.Add(256);
                }
            }
            using (var ms = new MemoryStream())
            using (var w = new BinaryWriter(ms))
            {
                w.Write((short)0);
                w.Write((short)1);
                w.Write((short)images.Count);
                int offset = 6 + 16 * images.Count;
                for (int i = 0; i < images.Count; i++)
                {
                    int s = sizes[i];
                    w.Write((byte)(s >= 256 ? 0 : s));
                    w.Write((byte)(s >= 256 ? 0 : s));
                    w.Write((byte)0);
                    w.Write((byte)0);
                    w.Write((short)1);
                    w.Write((short)32);
                    w.Write(images[i].Length);
                    w.Write(offset);
                    offset += images[i].Length;
                }
                foreach (var img in images) w.Write(img);
                w.Flush();
                return ms.ToArray();
            }
        }

        static byte[] ToDib(Bitmap bmp)
        {
            int s = bmp.Width;
            int maskStride = ((s + 31) / 32) * 4;
            using (var ms = new MemoryStream())
            using (var w = new BinaryWriter(ms))
            {
                w.Write(40); w.Write(s); w.Write(s * 2);
                w.Write((short)1); w.Write((short)32);
                w.Write(0); w.Write(s * s * 4 + maskStride * s);
                w.Write(0); w.Write(0); w.Write(0); w.Write(0);
                var data = bmp.LockBits(new Rectangle(0, 0, s, s), ImageLockMode.ReadOnly, PixelFormat.Format32bppArgb);
                var row = new byte[s * 4];
                for (int y = s - 1; y >= 0; y--)
                {
                    Marshal.Copy(data.Scan0 + y * data.Stride, row, 0, row.Length);
                    w.Write(row);
                }
                bmp.UnlockBits(data);
                w.Write(new byte[maskStride * s]);
                w.Flush();
                return ms.ToArray();
            }
        }

        internal static GraphicsPath Rounded(RectangleF r, float radius)
        {
            float d = Math.Min(radius * 2, Math.Min(r.Width, r.Height));
            var p = new GraphicsPath();
            p.AddArc(r.X, r.Y, d, d, 180, 90);
            p.AddArc(r.Right - d, r.Y, d, d, 270, 90);
            p.AddArc(r.Right - d, r.Bottom - d, d, d, 0, 90);
            p.AddArc(r.X, r.Bottom - d, d, d, 90, 90);
            p.CloseFigure();
            return p;
        }
    }

    // ------------------------------------------------------------------ Win32

    static class Native
    {
        [DllImport("user32.dll")] static extern bool SetProcessDpiAwarenessContext(IntPtr value);
        [DllImport("kernel32.dll")] static extern uint SetThreadExecutionState(uint flags);
        const uint EsContinuous = 0x80000000, EsSystemRequired = 0x1;
        static bool awake;

        // KeepAwake asks Windows not to sleep (the screen may still turn
        // off), until it's called with false; from the window's thread, which
        // lives as long as the program.
        public static void KeepAwake(bool on)
        {
            if (on == awake) return;
            SetThreadExecutionState(on ? EsContinuous | EsSystemRequired : EsContinuous);
            awake = on;
        }
        [DllImport("user32.dll")] static extern bool SetProcessDPIAware();
        [DllImport("user32.dll")] public static extern bool AllowSetForegroundWindow(int pid);
        [DllImport("dwmapi.dll")] static extern int DwmSetWindowAttribute(IntPtr window, int attribute, ref int value, int size);
        [DllImport("uxtheme.dll", CharSet = CharSet.Unicode)] static extern int SetWindowTheme(IntPtr window, string app, string ids);
        [DllImport("user32.dll")] static extern IntPtr SendMessage(IntPtr window, int message, IntPtr w, IntPtr l);

        // DarkTitle asks Windows for a dark or a light title bar (attribute 20,
        // or 19 before Windows 10 version 2004; older ones keep their light one).
        public static void DarkTitle(IntPtr window, bool dark)
        {
            int on = dark ? 1 : 0;
            try { if (DwmSetWindowAttribute(window, 20, ref on, 4) != 0) DwmSetWindowAttribute(window, 19, ref on, 4); }
            catch (Exception) { return; }
            // Windows 10 draws it again only when the window is activated or not.
            SendMessage(window, 0x0086, IntPtr.Zero, IntPtr.Zero);
            SendMessage(window, 0x0086, (IntPtr)(Form.ActiveForm != null && Form.ActiveForm.Handle == window ? 1 : 0), IntPtr.Zero);
        }

        public static void DarkScrollBar(IntPtr control) { try { SetWindowTheme(control, "DarkMode_Explorer", null); } catch (Exception) { } }

        public static void UseSystemDpi()
        {
            try { if (SetProcessDpiAwarenessContext(new IntPtr(-2))) return; }
            catch (EntryPointNotFoundException) { }
            try { SetProcessDPIAware(); } catch (EntryPointNotFoundException) { }
        }

        // Scale is the display scaling: 1 at 100%, 1.75 at 175%.
        public static float Scale(Control c)
        {
            using (var g = c.CreateGraphics()) return g.DpiX / 96f;
        }
    }
}
