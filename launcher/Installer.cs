using System;
using System.Diagnostics;
using System.IO;
using System.IO.Compression;
using System.Reflection;
using System.Windows.Forms;

static class Installer
{
    [STAThread]
    static int Main(string[] args)
    {
        Application.EnableVisualStyles();
        try
        {
            string target = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Programs", "CyanLink", ReleaseInfo.Version);
            string desktop = Environment.GetFolderPath(Environment.SpecialFolder.DesktopDirectory);
            bool quiet = args.Length == 3 && args[0] == "--test-install";
            if (quiet) { target = Path.GetFullPath(args[1]); desktop = Path.GetFullPath(args[2]); }
            Directory.CreateDirectory(target);
            Directory.CreateDirectory(desktop);
            using (Stream payload = Assembly.GetExecutingAssembly().GetManifestResourceStream("client.zip"))
            using (ZipArchive archive = new ZipArchive(payload))
            {
                foreach (ZipArchiveEntry entry in archive.Entries)
                {
                    string name = entry.FullName.Replace('/', '\\');
                    if (!name.StartsWith("CyanLink\\", StringComparison.OrdinalIgnoreCase) || entry.Name.Length == 0) continue;
                    string dest = Path.GetFullPath(Path.Combine(target, name.Substring(9)));
                    if (!dest.StartsWith(target + "\\", StringComparison.OrdinalIgnoreCase)) throw new InvalidDataException();
                    Directory.CreateDirectory(Path.GetDirectoryName(dest));
                    if (File.Exists(dest) && SameFile(dest, entry)) continue;
                    entry.ExtractToFile(dest, true);
                }
            }
            string exe = Path.Combine(target, "CyanLink.exe");
            if (!quiet) {
                string programs = Path.GetDirectoryName(target) + Path.DirectorySeparatorChar;
                var old = new System.Collections.Generic.List<Process>();
                foreach (string name in new string[] { "CyanLink", "cyanlink-core" }) {
                    foreach (Process item in Process.GetProcessesByName(name)) {
                        try {
                            string path = item.MainModule.FileName;
                            if (path.StartsWith(programs, StringComparison.OrdinalIgnoreCase) &&
                                !path.StartsWith(target + Path.DirectorySeparatorChar, StringComparison.OrdinalIgnoreCase)) old.Add(item);
                        } catch (System.ComponentModel.Win32Exception) { }
                          catch (InvalidOperationException) { }
                    }
                }
                if (old.Count > 0 && MessageBox.Show("切换到新版客户端？正在使用的通道会短暂重连。", "CyanLink 更新",
                    MessageBoxButtons.YesNo, MessageBoxIcon.Question) != DialogResult.Yes) return 0;
                foreach (Process item in old) {
                    try { if (!item.HasExited) { item.Kill(); item.WaitForExit(5000); } }
                    catch (InvalidOperationException) { }
                }
            }
            dynamic shell = Activator.CreateInstance(Type.GetTypeFromProgID("WScript.Shell"));
            dynamic shortcut = shell.CreateShortcut(Path.Combine(desktop, "CyanLink.lnk"));
            shortcut.TargetPath = exe;
            shortcut.WorkingDirectory = target;
            shortcut.IconLocation = exe + ",0";
            shortcut.Save();
            if (!quiet) {
                string installRoot=Path.GetDirectoryName(target);
                using(var key=Microsoft.Win32.Registry.CurrentUser.CreateSubKey(ReleaseInfo.Registration)) {
                    key.SetValue("DisplayName","CyanLink");
                    key.SetValue("DisplayVersion",ReleaseInfo.Version);
                    key.SetValue("DisplayIcon",exe);
                    key.SetValue("InstallLocation",installRoot);
                    key.SetValue("UninstallString","\""+Path.Combine(target,"Uninstall.exe")+"\"");
                    key.SetValue("NoModify",1);
                    key.SetValue("NoRepair",1);
                }
                using(var prefs=Microsoft.Win32.Registry.CurrentUser.CreateSubKey(ReleaseInfo.Preferences)) {
                    string manifest=Path.Combine(Path.GetDirectoryName(Assembly.GetExecutingAssembly().Location),"release.json");
                    if(prefs.GetValue("Source")==null && File.Exists(manifest)) prefs.SetValue("Source",manifest);
                }
                using (var run = Microsoft.Win32.Registry.CurrentUser.OpenSubKey(@"Software\Microsoft\Windows\CurrentVersion\Run",true)) {
                    if (run != null && run.GetValue("CyanLink") != null) run.SetValue("CyanLink","\""+exe+"\" --minimized");
                }
                Process.Start(exe);
            }
            return 0;
        }
        catch (Exception ex)
        {
            if (args.Length == 0) MessageBox.Show("安装失败：" + ex.Message, "CyanLink");
            return 1;
        }
    }

    static bool SameFile(string path, ZipArchiveEntry entry)
    {
        if (new FileInfo(path).Length != entry.Length) return false;
        using (var hash = System.Security.Cryptography.SHA256.Create())
        using (Stream disk = File.OpenRead(path))
        using (Stream packed = entry.Open())
            return Convert.ToBase64String(hash.ComputeHash(disk)) == Convert.ToBase64String(hash.ComputeHash(packed));
    }
}
