using System;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Net;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;
using Microsoft.Win32;

namespace CyanLink
{
    sealed class Release
    {
        public string version { get; set; }
        public string sha256 { get; set; }
        public string FileName { get { return "CyanLink-Setup-" + version + ".exe"; } }

        internal static Uri Source(string value)
        {
            value = value.Trim();
            if (Path.IsPathRooted(value)) {
                if (Directory.Exists(value)) value = Path.Combine(value,"release.json");
                return new Uri(Path.GetFullPath(value));
            }
            Uri address;
            if (Uri.TryCreate(value, UriKind.Absolute, out address) && address.Scheme == Uri.UriSchemeHttps)
                return address;
            throw new InvalidDataException("请选择 release.json 文件或填写它的 HTTPS 地址。");
        }

        static void ReadTo(Uri uri, Stream output, int limit)
        {
            if (uri.IsFile) {
                using (var f=File.OpenRead(uri.LocalPath)) Copy(f,output,limit);
                return;
            }
            // Older .NET Framework defaults can omit TLS 1.2.
            if ((int)ServicePointManager.SecurityProtocol != 0)
                ServicePointManager.SecurityProtocol |= SecurityProtocolType.Tls12;
            var request=(HttpWebRequest)WebRequest.Create(uri);
            request.CachePolicy = new System.Net.Cache.RequestCachePolicy(System.Net.Cache.RequestCacheLevel.Reload);
            request.AllowAutoRedirect=false;
            request.Timeout=20000;
            request.ReadWriteTimeout=20000;
            using (var response=(HttpWebResponse)request.GetResponse()) {
                if (response.StatusCode!=HttpStatusCode.OK) throw new IOException("更新源返回 "+(int)response.StatusCode);
                using (var stream=response.GetResponseStream()) Copy(stream,output,limit);
            }
        }
        static void Copy(Stream input,Stream output,int limit)
        {
            byte[] buf=new byte[65536];
            int n;
            while ((n=input.Read(buf,0,buf.Length))>0) {
                if (output.Length+n>limit) throw new InvalidDataException("更新文件过大");
                output.Write(buf,0,n);
            }
        }
        public static Release Check(Uri source)
        {
            using (var data=new MemoryStream()) {
                ReadTo(source,data,65536);
                var result=new JavaScriptSerializer().Deserialize<Release>(Encoding.UTF8.GetString(data.ToArray()).TrimStart('\uFEFF'));
                Version parsed;
                if (result==null || !Version.TryParse(result.version,out parsed) || parsed.Build<0 ||
                    parsed.ToString(3)!=result.version || !Regex.IsMatch(result.sha256??"", @"\A[0-9a-fA-F]{64}\z"))
                    throw new InvalidDataException("版本清单无效。");
                return result;
            }
        }
        public string Stage(Uri source)
        {
            string folder=Path.Combine(Path.GetTempPath(),"CyanLink-"+Guid.NewGuid().ToString("N"));
            Directory.CreateDirectory(folder);
            string path=Path.Combine(folder,FileName);
            try {
                using (var file=new FileStream(path,FileMode.CreateNew,FileAccess.ReadWrite,FileShare.None))
                using (var hash=SHA256.Create()) {
                    ReadTo(new Uri(source,FileName),file,128*1024*1024);
                    file.Position=0;
                    string actual=BitConverter.ToString(hash.ComputeHash(file)).Replace("-","");
                    if (!String.Equals(actual,sha256,StringComparison.OrdinalIgnoreCase))
                        throw new InvalidDataException("安装包校验失败，请重新获取发布文件。");
                }
                return path;
            } catch { File.Delete(path); Directory.Delete(folder); throw; }
        }
    }

    sealed class UpdateForm : Form
    {
        readonly TextBox source=new TextBox();
        readonly Label status=new Label();
        readonly Button check=new SoftButton();
        readonly Button browse=new SoftButton();
        readonly CheckBox custom = new CheckBox();
        bool busy;
        public UpdateForm()
        {
            Text="客户端更新"; Font=new Font("Microsoft YaHei UI",9); BackColor=Appearance.Canvas;
            AutoScaleMode=AutoScaleMode.None; ClientSize=new Size(470,265); FormBorderStyle=FormBorderStyle.FixedDialog;
            MaximizeBox=MinimizeBox=false; StartPosition=FormStartPosition.CenterParent;
            var title=Appearance.Caption("CyanLink "+ReleaseInfo.Version,17,true);title.SetBounds(20,12,430,40);Controls.Add(title);
            custom.Text = "使用自定义更新源";
            custom.SetBounds(20,60,220,30);
            Controls.Add(custom);
            using(var prefs=Registry.CurrentUser.OpenSubKey(ReleaseInfo.Preferences))
                source.Text=prefs==null?"":Convert.ToString(prefs.GetValue("Source",""));
            source.SetBounds(20,98,350,28); Controls.Add(source); Appearance.WrapField(source);
            browse.Text="选择";browse.SetBounds(381,95,69,33);Controls.Add(browse);
            browse.Click+=delegate { using(var picker=new OpenFileDialog{Filter="版本清单 (release.json)|release.json"}) if(picker.ShowDialog(this)==DialogResult.OK)source.Text=picker.FileName; };
            var github = Appearance.Caption("GitHub  ·  cyanovo/CyanLink", 10, true);
            github.SetBounds(20,95,430,34);
            Controls.Add(github);
            github.BringToFront();
            custom.CheckedChanged += delegate {
                github.Visible = !custom.Checked;
                source.Enabled = browse.Enabled = custom.Checked;
                status.Text = custom.Checked ? "选择本地 release.json 或输入 HTTPS 清单地址。" : "";
            };
            source.Enabled = browse.Enabled = false;
            status.SetBounds(20,146,430,53);status.ForeColor=Appearance.Secondary;Controls.Add(status);
            check.Text="检查更新";check.SetBounds(20,205,430,40);check.ForeColor=Color.White;check.BackColor=Appearance.Teal;Controls.Add(check);
            check.Click+=Check; AcceptButton=check;
            Shown += Check;
            FormClosing+=delegate(object s,FormClosingEventArgs e){if(busy && e.CloseReason==CloseReason.UserClosing)e.Cancel=true;};
            Ui.ScaleForm(this,470,265);
        }
        async void Check(object sender,EventArgs args)
        {
            if (busy) return;
            busy=true; custom.Enabled=check.Enabled=browse.Enabled=source.Enabled=false;
            try {
                var address=Release.Source(custom.Checked ? source.Text : ReleaseInfo.GitHubManifest);
                status.Text=custom.Checked ? "正在检查版本…" : "正在检查 GitHub 上的版本…";
                var release=await Task.Run(()=>Release.Check(address));
                if(custom.Checked)
                    using(var prefs=Registry.CurrentUser.CreateSubKey(ReleaseInfo.Preferences))prefs.SetValue("Source",source.Text.Trim());
                if (new Version(release.version)<=new Version(ReleaseInfo.Version)) { status.Text="已检查，发布版本为 "+release.version+"。当前无需更新。"; return; }
                status.Text="可更新至 "+release.version;
                if (MessageBox.Show(this,"下载并安装 "+release.version+"？更新期间通道将短暂重连。","发现新版本",MessageBoxButtons.YesNo,MessageBoxIcon.Question,MessageBoxDefaultButton.Button2)!=DialogResult.Yes)return;
                status.Text="正在获取并校验安装包…";
                string path=await Task.Run(()=>release.Stage(address));
                Process.Start(new ProcessStartInfo(path){UseShellExecute=true});
                status.Text="新版安装程序已打开。";
            } catch(Exception ex){status.Text=ex.Message;}
            finally {busy=false;custom.Enabled=check.Enabled=true;source.Enabled=browse.Enabled=custom.Checked;}
        }
    }
}
