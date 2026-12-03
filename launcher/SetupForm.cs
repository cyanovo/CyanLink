using System;
using System.Drawing;
using System.Collections.Generic;
using System.Threading.Tasks;
using System.Windows.Forms;

namespace CyanLink
{
    sealed class SetupForm : Form
    {
        readonly TextBox host, user, password, port, control;
        readonly bool uninstall;
        public string ServerID { get; private set; }
        readonly Button prepare = new SoftButton();
        readonly Label result = new Label();
        bool busy;

        public SetupForm(Dictionary<string,object> target = null)
        {
            uninstall = target != null;
            Text = uninstall ? "卸载服务器服务" : "配置服务器";
            StartPosition = FormStartPosition.CenterParent;
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MinimizeBox = MaximizeBox = false;
            ClientSize = new Size(480, 524);
            Font = new Font("Microsoft YaHei UI", 10);
            BackColor = Appearance.Canvas;
            var title = Appearance.Caption(uninstall ? "卸载服务器服务" : "服务器配置", 19, true);
            title.SetBounds(25, 18, 420, 41);
            Controls.Add(title);
            var group = new Panel { BackColor = Color.White };
            group.SetBounds(22, 76, 436, 259);
            Appearance.Round(group, 18);
            Controls.Add(group);
            host = Field(group, "服务器 IPv4", 20, uninstall ? J.S(target,"server") : "");
            user = Field(group, "SSH 用户名", 66, uninstall && J.I(target,"ssh_port")>0 ? J.S(target,"username") : "root");
            password = Field(group, "SSH 密码", 112, "");
            password.UseSystemPasswordChar = true;
            port = Field(group, "SSH 端口", 158, uninstall && J.I(target,"ssh_port")>0 ? J.I(target,"ssh_port").ToString() : "22");
            control = Field(group,"服务监听端口",204,uninstall ? J.I(target,"control_port").ToString() : "7000");
            host.ReadOnly = control.ReadOnly = uninstall;
            prepare.Text = uninstall ? "卸载此服务器的服务" : "安装并连接";
            prepare.SetBounds(22, 350, 436, 44);
            prepare.BackColor = uninstall ? Color.Firebrick : Appearance.Teal;
            prepare.ForeColor = Color.White;
            prepare.Click += Prepare;
            Controls.Add(prepare);
            AcceptButton = prepare;
            result.SetBounds(26, 412, 428, 86);
            result.ForeColor = Appearance.Secondary;
            result.Text = uninstall ? "本机在此服务器上配置了 " + J.Arr(target,"tunnels").Length + " 条通道。卸载将停止该服务器所有设备的通道。服务器配置和数据会保留。" : "适用于 Ubuntu / Debian x86_64。需要 SSH 密码登录及 root 或 sudo 权限。";
            Controls.Add(result);
            Ui.ScaleForm(this, 480, 524);
            FormClosing += delegate(object sender, FormClosingEventArgs args) { if (busy && args.CloseReason == CloseReason.UserClosing) args.Cancel = true; };
        }

        TextBox Field(Panel group, string label, int top, string value)
        {
            Label caption = new Label();
            caption.Text = label;
            caption.SetBounds(20, top + 4, 118, 29);
            group.Controls.Add(caption);
            TextBox box = new TextBox();
            box.AccessibleName = label;
            box.SetBounds(145, top, 268, 30);
            box.Text = value;
            group.Controls.Add(box);
            Appearance.WrapField(box);
            return box;
        }

        async void Prepare(object sender, EventArgs args)
        {
            int number, servicePort;
            if (!int.TryParse(control.Text,out servicePort) || servicePort<1 || servicePort>65535 || !int.TryParse(port.Text, out number) || number < 1 || number > 65535 || host.Text.Trim().Length == 0 || user.Text.Trim().Length == 0 || password.Text.Length == 0)
            { result.Text = "请填写服务器地址、用户名、密码和有效的 SSH、服务监听端口。"; return; }
            if (uninstall && MessageBox.Show(this,"卸载 " + host.Text + ":" + servicePort + " 上的 CyanLink？该服务器所有设备的通道都会断开。","确认卸载",MessageBoxButtons.YesNo,MessageBoxIcon.Warning,MessageBoxDefaultButton.Button2)!=DialogResult.Yes) return;
            var request = new { Host = host.Text.Trim(), User = user.Text.Trim(), Password = password.Text, Port = number, ControlPort = servicePort };
            busy = true;
            foreach (Control field in new Control[]{host,user,password,port,control,prepare}) field.Enabled = false;
            result.Text = uninstall ? "正在核对服务器身份并卸载服务…" : "正在通过 SSH 安装服务并验证连接，请稍候…";
            try
            {
                var reply = await Task.Run(delegate { return CoreApi.Call("POST", uninstall ? "/uninstall" : "/servers/add", request); });
                ServerID = J.S(reply,"id");
                busy = false;
                password.Clear();
                DialogResult = DialogResult.OK;
            }
            catch (Exception ex) { result.Text = ex.Message; }
            finally
            {
                busy = false;
                foreach (Control field in new Control[]{host,user,password,port,control,prepare}) field.Enabled = true;
            }
        }
    }
}
