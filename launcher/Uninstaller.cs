using System;
using System.Diagnostics;
using System.IO;
using System.Reflection;
using System.Threading;
using System.Windows.Forms;
using Microsoft.Win32;

internal static class Uninstaller
{
    static string InstallRoot { get { return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),"Programs","CyanLink"); } }

    [STAThread]
    static int Main(string[] args)
    {
        Application.EnableVisualStyles();
        try {
            if (args.Length==0) {
                string location = Path.GetDirectoryName(Assembly.GetExecutingAssembly().Location);
                if (!String.Equals(location, Path.Combine(InstallRoot, ReleaseInfo.Version), StringComparison.OrdinalIgnoreCase)) {
                    MessageBox.Show("当前是便携版。退出客户端后即可删除解压目录。", "卸载本机客户端");
                    return 0;
                }
                if (MessageBox.Show("卸载本机 CyanLink？这台电脑的通道将断开。服务器服务和本机连接配置会保留。","卸载 CyanLink 客户端",MessageBoxButtons.YesNo,MessageBoxIcon.Question,MessageBoxDefaultButton.Button2)!=DialogResult.Yes) return 0;
                string helper=Path.Combine(Path.GetTempPath(),"CyanLink-Uninstall-"+Guid.NewGuid().ToString("N")+".exe");
                File.Copy(Assembly.GetExecutingAssembly().Location,helper);
                Process.Start(helper,"--remove");
                return 0;
            }
            if (args.Length!=1 || args[0]!="--remove") return 1;
            // Remove only the registered per-user installation.
            string registered;
            using(var key=Registry.CurrentUser.OpenSubKey(ReleaseInfo.Registration))
                registered=key==null?"":Convert.ToString(key.GetValue("InstallLocation",""));
            if (!String.Equals(registered,InstallRoot,StringComparison.OrdinalIgnoreCase)) throw new IOException("找不到 CyanLink 的安装登记。");
            RemoveFiles(InstallRoot,Environment.GetFolderPath(Environment.SpecialFolder.DesktopDirectory));
            using(var run=Registry.CurrentUser.OpenSubKey(@"Software\Microsoft\Windows\CurrentVersion\Run",true))
                if(run!=null)run.DeleteValue("CyanLink",false);
            Registry.CurrentUser.DeleteSubKeyTree(ReleaseInfo.Registration,false);
            Registry.CurrentUser.DeleteSubKeyTree(ReleaseInfo.Preferences,false);
            MessageBox.Show("CyanLink 客户端已卸载。","CyanLink");
            return 0;
        } catch(Exception ex){MessageBox.Show(ex.Message,"卸载未完成");return 1;}
    }

    static void CheckDirectory(string path)
    {
        if ((File.GetAttributes(path)&FileAttributes.ReparsePoint)!=0)throw new IOException("安装目录包含重定向："+path);
    }
    internal static void RemoveFiles(string root,string desktop)
    {
        root=Path.GetFullPath(root);
        if (!Directory.Exists(root)) return;
        CheckDirectory(root);
        string prefix=root+Path.DirectorySeparatorChar;
        foreach(string name in new[]{"CyanLink","cyanlink-core"}) {
            foreach(var proc in Process.GetProcessesByName(name)) using(proc) {
                try {
                    string path=proc.MainModule.FileName;
                    if(path.StartsWith(prefix,StringComparison.OrdinalIgnoreCase)){proc.Kill();if(!proc.WaitForExit(8000))throw new IOException("程序仍在使用。");}
                } catch(InvalidOperationException) { }
            }
        }
        string shortcut=Path.Combine(desktop,"CyanLink.lnk");
        if(File.Exists(shortcut)) {
            dynamic shell=Activator.CreateInstance(Type.GetTypeFromProgID("WScript.Shell"));
            string target=shell.CreateShortcut(shortcut).TargetPath;
            if(target.StartsWith(prefix,StringComparison.OrdinalIgnoreCase))File.Delete(shortcut);
        }
        foreach(string dir in Directory.GetDirectories(root)) {
            Version version;
            if(!Version.TryParse(Path.GetFileName(dir),out version))continue;
            CheckDirectory(dir);
            string bin=Path.Combine(dir,"bin");
            if(Directory.Exists(bin)){
                CheckDirectory(bin);
                File.Delete(Path.Combine(bin,"cyanlink-core.exe"));
                File.Delete(Path.Combine(bin,"server.tar.gz"));
                DeleteEmpty(bin);
            }
            foreach(string file in new[]{"CyanLink.exe","使用说明.txt","Uninstall.exe"}) {
                string path=Path.Combine(dir,file);
                for(int attempt=0;;attempt++)try {File.Delete(path);break;}
                catch(IOException){if(attempt>=24)throw;Thread.Sleep(100);}
            }
            DeleteEmpty(dir);
        }
        DeleteEmpty(root);
    }
    static void DeleteEmpty(string dir){if(Directory.GetFileSystemEntries(dir).Length==0)Directory.Delete(dir);}
}
