using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Windows.Forms;

namespace CyanLink
{
    static class Appearance
    {
        public static readonly Color Canvas = Color.FromArgb(240, 244, 245);
        public static readonly Color Ink = Color.FromArgb(18, 43, 46);
        public static readonly Color Secondary = Color.FromArgb(77, 101, 105);
        public static readonly Color Teal = Color.FromArgb(0, 105, 98);
        public static readonly Color Tint = Color.FromArgb(231, 243, 240);

        public static Icon BrandIcon(int size)
        {
            using (var stream=typeof(Appearance).Assembly.GetManifestResourceStream("CyanLink.icon"))
            {
                if(stream==null)return (Icon)SystemIcons.Application.Clone();
                using(var icon=new Icon(stream,new Size(size,size))) return (Icon)icon.Clone();
            }
        }

        public static GraphicsPath Curve(RectangleF rect, float radius)
        {
            float d = Math.Min(radius * 2, Math.Min(rect.Width, rect.Height));
            var path = new GraphicsPath();
            path.AddArc(rect.Left, rect.Top, d, d, 180, 90);
            path.AddArc(rect.Right-d, rect.Top, d, d, 270, 90);
            path.AddArc(rect.Right-d, rect.Bottom-d, d, d, 0, 90);
            path.AddArc(rect.Left, rect.Bottom-d, d, d, 90, 90);
            path.CloseFigure();
            return path;
        }

        public static void Round(Control control, int radius)
        {
            EventHandler resize = delegate {
                if (control.Width < 2 || control.Height < 2) return;
                using (var path = Curve(control.ClientRectangle, Ui.S(radius))) {
                    var old = control.Region;
                    control.Region = new Region(path);
                    if (old != null) old.Dispose();
                }
            };
            control.Resize += resize;
            resize(control, EventArgs.Empty);
        }

        public static Label Caption(string text, float size, bool bold)
        {
            return new Label { Text = text, AutoSize = false, AutoEllipsis = true,
                BackColor = Color.Transparent, ForeColor = Ink,
                Font = new Font("Microsoft YaHei UI", size, bold ? FontStyle.Bold : FontStyle.Regular),
                TextAlign = ContentAlignment.MiddleLeft };
        }

        // Keep the editable native control, its shortcuts and its automation peer.
        public static void WrapField(Control field)
        {
            var form = field.Parent;
            var bounds = field.Bounds;
            var outer = new FieldPanel { BackColor = Color.White, Bounds = new Rectangle(bounds.X, bounds.Y-2, bounds.Width, 32), TabIndex = field.TabIndex };
            form.Controls.Add(outer);
            Round(outer, 9);
            outer.Controls.Add(field);
            var text = field as TextBox;
            if (text != null) text.BorderStyle = BorderStyle.None;
            var combo = field as ComboBox;
            if (combo != null) combo.FlatStyle = FlatStyle.Flat;
            field.BackColor = Color.White;
            field.ForeColor = Ink;
            field.SetBounds(10, Math.Max(2,(outer.Height-field.Height)/2), outer.Width-20, field.Height);
            outer.Paint += delegate(object s, PaintEventArgs e) {
                e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
                using (var line = new Pen(field.Focused ? Teal : Color.FromArgb(210,222,221), field.Focused ? 2 : 1))
                using (var path = Curve(new RectangleF(1,1,outer.Width-2,outer.Height-2),Ui.S(9)))
                    e.Graphics.DrawPath(line,path);
            };
            field.Enter += delegate { outer.Invalidate(); };
            field.Leave += delegate { outer.Invalidate(); };
        }
    }

    // Native labels can wrap even when AutoEllipsis is enabled.
    sealed class NameLabel : Label
    {
        readonly ToolTip fullName = new ToolTip();

        public NameLabel()
        {
            AutoSize = false;
            ForeColor = Appearance.Ink;
            TextAlign = ContentAlignment.MiddleLeft;
            SetStyle(ControlStyles.ResizeRedraw, true);
        }

        protected override void OnTextChanged(EventArgs e)
        {
            base.OnTextChanged(e);
            fullName.SetToolTip(this, Text);
        }

        protected override void OnPaint(PaintEventArgs e)
        {
            var flags = TextFormatFlags.SingleLine | TextFormatFlags.EndEllipsis |
                TextFormatFlags.VerticalCenter | TextFormatFlags.NoPrefix;
            if (TextAlign == ContentAlignment.MiddleRight) flags |= TextFormatFlags.Right;
            TextRenderer.DrawText(e.Graphics, Text, Font, ClientRectangle, ForeColor, flags);
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing) fullName.Dispose();
            base.Dispose(disposing);
        }
    }

    sealed class FieldPanel : Panel
    {
        protected override void OnLayout(LayoutEventArgs e)
        {
            base.OnLayout(e);
            if (Controls.Count == 0) return;
            Control field = Controls[0];
            int inset = Ui.S(9);
            field.SetBounds(inset, Math.Max(1, (ClientSize.Height-field.Height)/2),
                Math.Max(1, ClientSize.Width-2*inset), field.Height);
        }
    }

    sealed class SoftButton : Button
    {
        bool hover, down;
        public SoftButton()
        {
            SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer, true);
            FlatStyle = FlatStyle.Flat;
            FlatAppearance.BorderSize = 0;
            BackColor = Appearance.Tint;
            ForeColor = Appearance.Teal;
            Font = new Font("Microsoft YaHei UI",9F,FontStyle.Bold);
            Cursor = Cursors.Hand;
        }
        protected override void OnMouseEnter(EventArgs e) { base.OnMouseEnter(e); hover=true; Invalidate(); }
        protected override void OnMouseLeave(EventArgs e) { base.OnMouseLeave(e); hover=down=false; Invalidate(); }
        protected override void OnMouseDown(MouseEventArgs e) { base.OnMouseDown(e); down=true; Invalidate(); }
        protected override void OnMouseUp(MouseEventArgs e) { base.OnMouseUp(e); down=false; Invalidate(); }
        protected override void OnPaint(PaintEventArgs e)
        {
            Graphics g=e.Graphics;
            g.Clear(Parent == null ? Appearance.Canvas : Parent.BackColor);
            g.SmoothingMode=SmoothingMode.AntiAlias;
            Color fill=Enabled ? BackColor : Color.FromArgb(226,232,232);
            if (Enabled && (hover || down)) fill=ControlPaint.Dark(fill, down ? .13f : .06f);
            using (var path=Appearance.Curve(new RectangleF(.5f,.5f,Width-1,Height-1),Math.Min(Ui.S(13), Height/2)))
            using (var brush=new SolidBrush(fill)) g.FillPath(brush,path);
            TextRenderer.DrawText(g,Text,Font,ClientRectangle,Enabled ? ForeColor : Appearance.Secondary,
                TextFormatFlags.HorizontalCenter | TextFormatFlags.VerticalCenter | TextFormatFlags.SingleLine | TextFormatFlags.EndEllipsis);
            if (Focused && ShowFocusCues) ControlPaint.DrawFocusRectangle(g,Rectangle.Inflate(ClientRectangle,-6,-5),ForeColor,fill);
        }
    }

    // A diagram of a signal reaching a stack of server blades, drawn at device resolution.
    sealed class ServerBanner : Panel
    {
        public ServerBanner() { DoubleBuffered=true; ResizeRedraw=true; }
        protected override void OnPaintBackground(PaintEventArgs e)
        {
            Graphics g=e.Graphics;
            using (var fill = new LinearGradientBrush(ClientRectangle,Color.FromArgb(13,49,56),Color.FromArgb(16,106,98),15f)) g.FillRectangle(fill,ClientRectangle);
            var state=g.Save();
            float scale=Height/152f;
            g.TranslateTransform(Width-205*scale, 0);
            g.ScaleTransform(scale,scale);
            g.SmoothingMode=SmoothingMode.AntiAlias;
            using (var dust=new SolidBrush(Color.FromArgb(48,184,243,222))) {
                for(int x=-28;x<230;x+=12) for(int y=7;y<153;y+=12) g.FillEllipse(dust,x,y,1.6f,1.6f);
            }
            using (var wire=new Pen(Color.FromArgb(130,111,222,196),1.4f)) {
                g.DrawLines(wire,new[]{new PointF(6,133),new PointF(37,115),new PointF(52,122),new PointF(104,94)});
                g.DrawLines(wire,new[]{new PointF(136,91),new PointF(165,108),new PointF(212,82)});
            }
            for(int i=2;i>=0;i--) {
                float y=39+i*15;
                var a=new PointF(53,y+23);var b=new PointF(101,y);var c=new PointF(154,y+23);var d=new PointF(106,y+48);
                using(var side=new SolidBrush(Color.FromArgb(16,93,89))) g.FillPolygon(side,new[]{a,d,new PointF(d.X,d.Y+8),new PointF(a.X,a.Y+8)});
                using(var side=new SolidBrush(Color.FromArgb(39,154,135))) g.FillPolygon(side,new[]{d,c,new PointF(c.X,c.Y+8),new PointF(d.X,d.Y+8)});
                using(var top=new LinearGradientBrush(new RectangleF(52,y,104,48), i==0?Color.FromArgb(157,247,213):Color.FromArgb(106,207,185),Color.FromArgb(39,155,144),25f)) g.FillPolygon(top,new[]{a,b,c,d});
                using(var edge=new Pen(Color.FromArgb(180,198,255,232),1)) g.DrawPolygon(edge,new[]{a,b,c,d});
                using(var light=new SolidBrush(Color.FromArgb(197,255,223))) g.FillEllipse(light,139,y+33,3,3);
            }
            g.Restore(state);
        }
    }
}
