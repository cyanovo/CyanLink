using System;
using System.Drawing;
using System.IO;
using System.Text;
using System.Windows.Forms;

namespace CyanLink
{
    static class DesktopLog
    {
        static readonly object writeLock = new object();

        internal static void Write(string message)
        {
            lock (writeLock) Append(message);
        }

        static void Append(string message)
        {
            try {
                string dir = Path.Combine(CoreApi.DataDir(), "logs");
                Directory.CreateDirectory(dir);
                string path = Path.Combine(dir, "desktop.log");
                if (File.Exists(path) && new FileInfo(path).Length >= 1048576) {
                    if (File.Exists(path + ".1")) File.Delete(path + ".1");
                    File.Move(path, path + ".1");
                }
                File.AppendAllText(path, DateTimeOffset.Now.ToString("yyyy-MM-dd HH:mm:ss zzz") + " " +
                    message.Replace("\r"," ").Replace("\n"," ") + Environment.NewLine, new UTF8Encoding(false));
            } catch (IOException) { }
              catch (UnauthorizedAccessException) { }
        }
    }

    sealed class HistoryDialog : Form
    {
        readonly ComboBox sources = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList };
        readonly TextBox contents = new TextBox { ReadOnly=true, Multiline=true, WordWrap=false, ScrollBars=ScrollBars.Both, Dock=DockStyle.Fill };
        readonly string[] paths;

        public HistoryDialog(string profile)
        {
            Text = "历史日志";
            Font = new Font("Microsoft YaHei UI", 9);
            BackColor = Appearance.Canvas;
            StartPosition = FormStartPosition.CenterParent;
            ClientSize = new Size(Ui.S(620), Ui.S(380));
            var bar = new FlowLayoutPanel { Dock=DockStyle.Top, Height=Ui.S(46), Padding=new Padding(Ui.S(6)), WrapContents=false };
            string root = CoreApi.DataDir();
            string server = profile == "default" ? root : Path.Combine(root, "servers", profile);
            string core = Path.Combine(server, "logs", "core.log");
            string desktop = Path.Combine(root, "logs", "desktop.log");
            paths = new[]{core,desktop,core+".1",desktop+".1"};
            sources.Items.AddRange(new object[]{"当前服务器 · 核心日志","本机 · 客户端日志","当前服务器 · 上一份核心日志","本机 · 上一份客户端日志"});
            sources.Width = Ui.S(232);
            bar.Controls.Add(sources);
            var refresh = new SoftButton { Text="刷新", Width=Ui.S(76), Height=Ui.S(28) };
            refresh.Click += delegate { ReadLog(); };
            bar.Controls.Add(refresh);
            Controls.Add(contents);
            Controls.Add(bar);
            sources.SelectedIndexChanged += delegate { ReadLog(); };
            sources.SelectedIndex = File.Exists(core) ? 0 : 1;
        }

        void ReadLog()
        {
            try {
                using (var stream = new FileStream(paths[sources.SelectedIndex], FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete))
                using (var reader = new StreamReader(stream, Encoding.UTF8)) {
                    if (stream.Length > 1048576) { stream.Seek(-1048576, SeekOrigin.End); reader.ReadLine(); }
                    contents.Text = reader.ReadToEnd().Replace("\r\n","\n").Replace("\n",Environment.NewLine);
                    contents.SelectionStart = contents.TextLength;
                    contents.ScrollToCaret();
                }
            } catch (FileNotFoundException) { contents.Text = "暂无日志。"; }
              catch (DirectoryNotFoundException) { contents.Text = "暂无日志。"; }
              catch (Exception ex) { contents.Text = "无法读取日志：" + ex.Message; }
        }
    }
}
