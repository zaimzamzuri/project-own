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
        // OwnDesktop.exe --tray             start in the tray (used when starting with Windows)
        // OwnDesktop.exe --make-icon FILE   write app.ico (used when building)
        [STAThread]
        static int Main(string[] args)
        {
            if (args.Length == 2 && args[0] == "--make-icon") { Icons.SaveIco(args[1]); return 0; }
            bool created;
            using (var one = new Mutex(true, "ProjectOWN.Desktop", out created))
            {
                if (!created)
                {
                    MessageBox.Show("Project OWN Desktop is already running. Look for its icon next to the clock.",
                        "Project OWN Desktop", MessageBoxButtons.OK, MessageBoxIcon.Information);
                    return 0;
                }
                Native.UseSystemDpi();
                Application.EnableVisualStyles();
                Application.SetCompatibleTextRenderingDefault(false);
                Application.Run(new MainForm(args.Length > 0 && args[0] == "--tray"));
            }
            return 0;
        }
    }

    // ------------------------------------------------------------------ WSL

    // Wsl runs wsl.exe and reads what it prints. WSL_UTF8=1 makes wsl.exe's
    // own messages UTF-8 too (they're UTF-16 otherwise).
    static class Wsl
    {
        public const string Distro = "ProjectOWN";
        public const int PanelPort = 8443;
        public const string InstallUrl = "https://zaimzamzuri.github.io/project-own/install";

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
        readonly Label status, statusDot, hint;
        readonly Button setupBtn, openBtn, startBtn, folderBtn, shellBtn;
        readonly CheckBox autostart, keepAwake;
        readonly TextBox log;
        readonly NotifyIcon tray;
        readonly ToolStripMenuItem trayStart;
        readonly System.Windows.Forms.Timer poll;
        Process keepAlive;
        volatile bool busy;
        bool startHidden, toldAboutTray, quitting;

        static readonly Color Ink = Color.FromArgb(22, 21, 15), Paper = Color.FromArgb(242, 239, 231),
            Signal = Color.FromArgb(226, 73, 47), Muted = Color.FromArgb(106, 102, 90), Ok = Color.FromArgb(44, 122, 75);

        public MainForm(bool hidden)
        {
            startHidden = hidden;
            Text = "Project OWN Desktop";
            Icon = Icons.MakeMultiSize();
            Font = new Font("Segoe UI", 9.75f);
            BackColor = Paper;
            ForeColor = Ink;
            // Everything below sizes itself from the font, so it looks the
            // same at 100% or 175% display scaling.
            float k = Native.Scale(this);
            ClientSize = new Size((int)(660 * k), (int)(540 * k));
            MinimumSize = new Size((int)(560 * k), (int)(480 * k));
            StartPosition = FormStartPosition.CenterScreen;
            Padding = new Padding((int)(18 * k), (int)(12 * k), (int)(18 * k), (int)(12 * k));

            var title = new Label { Text = "Project OWN Desktop", Font = new Font("Segoe UI Semibold", 17f), AutoSize = true, Margin = new Padding(0) };
            var sub = new Label
            {
                Text = "Open Web Node, on this PC: build sites with the same stack as your server, or host them from here, no Linux to install.",
                ForeColor = Muted, AutoSize = true, Margin = new Padding(2, 2, 0, (int)(10 * k)), MaximumSize = new Size((int)(600 * k), 0)
            };
            statusDot = new Label { Text = "●", ForeColor = Muted, AutoSize = true, Font = new Font("Segoe UI", 11f), Margin = new Padding(0, 0, 2, 0) };
            status = new Label { Text = "Checking…", AutoSize = true, Font = new Font("Segoe UI Semibold", 10.5f), Margin = new Padding(0, 1, 0, 0) };
            var statusRow = Flow(statusDot, status);
            hint = new Label { Text = "", ForeColor = Muted, AutoSize = true, MaximumSize = new Size((int)(600 * k), 0), Margin = new Padding(2, 0, 0, (int)(10 * k)) };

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

            autostart = new CheckBox { Text = "Start with Windows (in the tray)", AutoSize = true, Checked = Autostart.On, Margin = new Padding(2, (int)(8 * k), (int)(18 * k), (int)(6 * k)) };
            autostart.CheckedChanged += (s, e) => Autostart.Set(autostart.Checked);
            keepAwake = new CheckBox { Text = "Keep this PC awake while it runs (to host sites from it)", AutoSize = true, Checked = Hosting.KeepAwake, Margin = new Padding(2, (int)(8 * k), (int)(18 * k), (int)(6 * k)) };
            keepAwake.CheckedChanged += (s, e) => { Hosting.KeepAwake = keepAwake.Checked; RefreshStatus(); };
            var hostLink = new LinkLabel { Text = "Host sites from this PC…", AutoSize = true, LinkColor = Signal, Margin = new Padding(0, (int)(10 * k), (int)(18 * k), 0) };
            hostLink.LinkClicked += (s, e) => ShowHosting();
            var removeLink = new LinkLabel { Text = "Remove from this PC…", AutoSize = true, LinkColor = Muted, Margin = new Padding(0, (int)(10 * k), 0, 0) };
            removeLink.LinkClicked += (s, e) => Remove();
            var options = Flow(autostart, keepAwake, hostLink, removeLink);

            log = new TextBox
            {
                Multiline = true, ReadOnly = true, ScrollBars = ScrollBars.Vertical, WordWrap = true, Dock = DockStyle.Fill,
                BackColor = Ink, ForeColor = Color.FromArgb(236, 232, 221), BorderStyle = BorderStyle.None,
                Font = new Font("Cascadia Mono", 9f), Margin = new Padding(0, (int)(4 * k), 0, (int)(8 * k))
            };
            if (log.Font.Name != "Cascadia Mono") log.Font = new Font("Consolas", 9f);

            var help = new LinkLabel { Text = "Help and source: github.com/zaimzamzuri/project-own", AutoSize = true, LinkColor = Signal, Margin = new Padding(0) };
            help.LinkClicked += (s, e) => Open("https://github.com/zaimzamzuri/project-own");

            var page = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 1, BackColor = Paper };
            page.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            foreach (Control c in new Control[] { title, sub, statusRow, hint, buttons, options, log, help })
            {
                page.RowStyles.Add(c == log ? new RowStyle(SizeType.Percent, 100) : new RowStyle(SizeType.AutoSize));
                page.Controls.Add(c);
            }
            Controls.Add(page);

            var menu = new ContextMenuStrip();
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

            Say("Project OWN Desktop " + Application.ProductVersion + ". Project OWN stands for Open Web Node.");
        }

        static FlowLayoutPanel Flow(params Control[] items)
        {
            var f = new FlowLayoutPanel { AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, WrapContents = true, Margin = new Padding(0), Padding = new Padding(0) };
            f.Controls.AddRange(items);
            return f;
        }

        Button MakeButton(string text, bool primary)
        {
            var b = new Button
            {
                Text = text, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, FlatStyle = FlatStyle.Flat, Cursor = Cursors.Hand,
                Padding = new Padding(10, 5, 10, 5), Margin = new Padding(0, 0, 8, 4)
            };
            b.FlatAppearance.BorderColor = primary ? Signal : Color.FromArgb(195, 187, 168);
            b.BackColor = primary ? Signal : Color.FromArgb(251, 250, 246);
            b.ForeColor = primary ? Color.White : Ink;
            if (primary) b.Font = new Font("Segoe UI Semibold", 9.75f);
            return b;
        }

        protected override void OnShown(EventArgs e)
        {
            base.OnShown(e);
            if (startHidden) Hide();
            RunBusy(() =>
            {
                RefreshStatus();
                // Starting with Windows: bring Project OWN up too.
                if (startHidden && Wsl.Exists() && File.Exists(Marker)) StartAndWait();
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
            StopKeepAlive();
            Native.KeepAwake(false);
            tray.Visible = false;
            base.OnFormClosing(e);
        }

        void ShowWindow() { Show(); WindowState = FormWindowState.Normal; Activate(); }

        // ShowHosting says how an old laptop or a spare PC hosts sites with
        // Project OWN, with no router settings and nothing to format.
        void ShowHosting()
        {
            MessageBox.Show(this,
                "This PC can host your sites for the whole internet, as it is: no need to wipe it for Linux, and no router settings.\n\n" +
                "1. Tick Start with Windows and Keep this PC awake, and keep it plugged in.\n\n" +
                "2. In the panel, add each site with its own domain.\n\n" +
                "3. On the panel's Remote access page, install Cloudflare Tunnel and connect it (your domain's DNS at Cloudflare, a free account). " +
                "Visitors reach your sites through Cloudflare, which gives them a certificate; this PC opens the connection itself, so nothing is opened on your router.\n\n" +
                "The panel stays on this PC only: nobody on the internet can reach it.\n\n" +
                "Good to know: closing a laptop's lid still puts it to sleep unless Windows' power options say \"Do nothing\"; " +
                "Windows Update restarts it now and then, and Project OWN comes back once you sign in. Step by step, with pictures: the Remote access page of the docs.",
                "Host sites from this PC", MessageBoxButtons.OK, MessageBoxIcon.Information);
        }

        void Quit()
        {
            quitting = true;
            RunBusy(() => { Stop(); Ui(Close); });
        }

        // ---- state

        // Marker says setup finished on this PC (the distribution alone may be half set up).
        static string Marker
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
                if (!wsl) SetStatus(Muted, "Not set up yet", "Windows needs WSL (its built-in Linux) first. Set up adds it; Windows then restarts once.");
                else if (!ready) SetStatus(Muted, "Not set up yet", "Set up downloads Debian into WSL and installs Project OWN there. About 10 minutes.");
                else if (up) SetStatus(Ok, "Running", "Panel at http://localhost:" + Wsl.PanelPort + " · sites at http://NAME.localhost");
                else if (Running()) SetStatus(Signal, "Starting…", "Waiting for the panel to answer.");
                else SetStatus(Muted, "Stopped", "Start it to work on your sites. It uses memory only while running.");
            });
        }

        void SetStatus(Color c, string text, string more)
        {
            statusDot.ForeColor = c;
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
                bool yes = false;
                Ui(() => yes = MessageBox.Show(this,
                    "Project OWN runs in WSL, the Linux that's built into Windows. It isn't turned on yet.\n\n" +
                    "Turn it on now? Windows asks for permission, and you'll need to restart the PC once. Then open Project OWN Desktop again.",
                    "Turn on WSL", MessageBoxButtons.OKCancel, MessageBoxIcon.Information) == DialogResult.OK);
                if (!yes) return;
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
            try { Process.Start("explorer.exe", @"\\wsl.localhost\" + Wsl.Distro + @"\srv\own\sites"); }
            catch (Exception e) { Say("Couldn't open the sites folder: " + e.Message); }
        }

        void OpenTerminal()
        {
            try { Process.Start(new ProcessStartInfo("wsl.exe", "-d " + Wsl.Distro + " -u root --cd /srv/own/sites") { UseShellExecute = true }); }
            catch (Exception e) { Say("Couldn't open a terminal: " + e.Message); }
        }

        void Remove()
        {
            if (MessageBox.Show(this, "Remove Project OWN from this PC?\n\nThis deletes its Linux system with every site, database and file in it. It can't be undone.",
                "Remove Project OWN", MessageBoxButtons.OKCancel, MessageBoxIcon.Warning) != DialogResult.OK) return;
            if (MessageBox.Show(this, "Really delete every site and database in Project OWN Desktop?", "Remove Project OWN",
                MessageBoxButtons.YesNo, MessageBoxIcon.Warning, MessageBoxDefaultButton.Button2) != DialogResult.Yes) return;
            RunBusy(() =>
            {
                Stop();
                Wsl.Run("--unregister " + Wsl.Distro, Say, null);
                try { File.Delete(Marker); } catch { }
                Autostart.Set(false);
                Ui(() => autostart.Checked = false);
                Say("Removed. Set up starts again from scratch.");
            });
        }

        // ---- helpers

        void Say(string line)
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

        static GraphicsPath Rounded(RectangleF r, float radius)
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
