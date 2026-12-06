using System;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Web.Script.Serialization;
using System.Windows.Forms;

namespace CyanLink
{
    sealed class LineProject
    {
        public string Note { get; set; }
        public string Folder { get; set; }
        public string Command { get; set; }

        internal static string Location(string server, string tunnel)
        {
            if (String.IsNullOrEmpty(server) || String.IsNullOrEmpty(tunnel))
                throw new InvalidDataException("无法识别线路。");
            using (var sha = SHA256.Create()) {
                var key = sha.ComputeHash(Encoding.UTF8.GetBytes(server + "\0" + tunnel));
                return Path.Combine(CoreApi.DataDir(), "projects", BitConverter.ToString(key).Replace("-", "") + ".json");
            }
        }

        internal static LineProject Read(string path)
        {
            if (!File.Exists(path)) return new LineProject();
            var project = new JavaScriptSerializer().Deserialize<LineProject>(File.ReadAllText(path));
            if (project == null) throw new InvalidDataException("线路设置文件为空。");
            return project;
        }

        internal void Save(string path)
        {
            if (String.IsNullOrEmpty(Note) && String.IsNullOrEmpty(Command) && String.IsNullOrEmpty(Folder)) {
                if (File.Exists(path)) File.Delete(path);
                return;
            }
            Directory.CreateDirectory(Path.GetDirectoryName(path));
            string temp = path + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try {
                File.WriteAllText(temp, new JavaScriptSerializer().Serialize(this));
                if (File.Exists(path)) File.Replace(temp, path, null);
                else File.Move(temp, path);
            } finally { if (File.Exists(temp)) File.Delete(temp); }
        }

        internal void Validate()
        {
            if (!String.IsNullOrEmpty(Folder) && (!Path.IsPathRooted(Folder) || !Directory.Exists(Folder)))
                throw new DirectoryNotFoundException("请选择已存在的项目目录。");
            if (!String.IsNullOrWhiteSpace(Command) && String.IsNullOrWhiteSpace(Folder))
                throw new InvalidDataException("请为启动命令选择项目目录。");
        }

        internal Process Start()
        {
            Validate();
            if (String.IsNullOrWhiteSpace(Command)) throw new InvalidOperationException("请先填写项目启动命令。");
            var info = new ProcessStartInfo(Path.Combine(Environment.SystemDirectory, "cmd.exe"),
                "/d /s /c \"" + Command + "\"");
            info.WorkingDirectory = Folder;
            info.UseShellExecute = true;
            return Process.Start(info);
        }
    }

    sealed class LineProjectDialog : Form
    {
        readonly TextBox note, folder, command;
        public LineProject Value { get; private set; }

        public LineProjectDialog(LineProject current)
        {
            Text = "线路备注与项目";
            Font = new Font("Microsoft YaHei UI", 9F);
            AutoScaleMode = AutoScaleMode.None;
            BackColor = Appearance.Canvas;
            ClientSize = new Size(460, 354);
            StartPosition = FormStartPosition.CenterParent;
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MinimizeBox = MaximizeBox = false;
            note = Field("线路备注", current.Note, 16, 420);
            note.Font = new Font(Font.FontFamily, 12F, FontStyle.Bold);
            folder = Field("项目目录", current.Folder, 88, 340);
            var browse = new SoftButton { Text = "选择" };
            browse.SetBounds(370, 116, 70, 32);
            browse.Click += delegate {
                using (var picker = new FolderBrowserDialog { SelectedPath = folder.Text })
                    if (picker.ShowDialog(this) == DialogResult.OK) folder.Text = picker.SelectedPath;
            };
            Controls.Add(browse);
            command = Field("启动命令（Windows CMD）", current.Command, 164, 420);
            var hint = Appearance.Caption("例如 npm run dev。点击线路上的「启动项目」时运行。", 9, false);
            hint.SetBounds(20, 231, 420, 35);
            Controls.Add(hint);
            var cancel = new SoftButton { Text = "取消", DialogResult = DialogResult.Cancel };
            cancel.SetBounds(250, 293, 86, 38);
            Controls.Add(cancel);
            CancelButton = cancel;
            var save = new SoftButton { Text = "保存", BackColor = Appearance.Teal, ForeColor = Color.White };
            save.SetBounds(346, 293, 94, 38);
            Controls.Add(save);
            AcceptButton = save;
            save.Click += delegate {
                var value = new LineProject { Note = note.Text.Trim(), Folder = folder.Text.Trim(), Command = command.Text.Trim() };
                try { value.Validate(); Value = value; DialogResult = DialogResult.OK; }
                catch (Exception ex) { MessageBox.Show(this, ex.Message, Text); }
            };
            Ui.ScaleForm(this, 460, 354);
        }

        TextBox Field(string caption, string value, int top, int width)
        {
            var label = Appearance.Caption(caption, 10, true);
            label.SetBounds(20, top, 420, 25);
            Controls.Add(label);
            var field = new TextBox { Text = value, AccessibleName = caption };
            field.SetBounds(20, top + 31, width, 28);
            Controls.Add(field);
            Appearance.WrapField(field);
            return field;
        }
    }
}
