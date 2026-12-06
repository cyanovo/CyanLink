using System;
using System.Drawing;
using System.Net.Sockets;
using System.Threading.Tasks;
using System.Windows.Forms;

namespace CyanLink
{
    sealed class PortCheckDialog : Form
    {
        internal static string Probe(string host, int port)
        {
            try {
                using (var client = new TcpClient()) {
                    var result = client.BeginConnect(host, port, null, null);
                    using (var completed = result.AsyncWaitHandle) {
                        if (!completed.WaitOne(4000)) return "连接超时";
                        client.EndConnect(result);
                    }
                }
                return "TCP 可连接";
            } catch (SocketException ex) {
                return ex.SocketErrorCode == SocketError.ConnectionRefused ? "连接被拒绝" : ex.Message;
            } catch (Exception ex) { return ex.Message; }
        }

        public PortCheckDialog(int local, int remote, string url, bool enabled, string registration)
        {
            Text = "检测连通性";
            Font = new Font("Microsoft YaHei UI",9);
            StartPosition = FormStartPosition.CenterParent;
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = MinimizeBox = false;
            AutoScaleMode = AutoScaleMode.None;
            BackColor = Appearance.Canvas;
            ClientSize = new Size(452, 238);
            Uri address;
            bool valid = Uri.TryCreate(url, UriKind.Absolute, out address) &&
                (address.Scheme == "http" || address.Scheme == "https") && address.Port == remote;
            string endpoint = valid ? address.Authority : "地址无效";
            var localResult = ResultRow("本机端口    127.0.0.1:" + local, 12);
            var publicResult = ResultRow("公网入口    " + endpoint, 92);
            var summary = Appearance.Caption(registration + "    ·    从此电脑发起 TCP 检测", 9, false);
            summary.SetBounds(18, 191, 416, 32);
            Controls.Add(summary);
            Ui.ScaleForm(this,452,238);
            Shown += async delegate {
                var localTest = Task.Run(() => Probe("127.0.0.1",local));
                var publicTest = enabled && valid ? Task.Run(() => Probe(address.DnsSafeHost,remote)) :
                    Task.FromResult(enabled ? "缺少有效公网地址" : "线路已停用，已跳过");
                var results = await Task.WhenAll(localTest,publicTest);
                DesktopLog.Write("端口检测 127.0.0.1:" + local + " " + results[0] + "，公网 " + endpoint + " " + results[1]);
                if (IsDisposed || Disposing) return;
                localResult.Text = results[0];
                publicResult.Text = results[1];
            };
        }

        Label ResultRow(string title, int y)
        {
            var name = Appearance.Caption(title,10,true);
            name.SetBounds(18,y,416,28);
            Controls.Add(name);
            var result = Appearance.Caption("正在检测…",10,false);
            result.SetBounds(18,y+28,416,46);
            Controls.Add(result);
            return result;
        }
    }
}
