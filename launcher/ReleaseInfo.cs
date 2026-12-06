using System.Reflection;
[assembly: AssemblyVersion("1.2.6.0")]
[assembly: AssemblyProduct("CyanLink")]
internal static class ReleaseInfo
{
    internal static string Version { get { return typeof(ReleaseInfo).Assembly.GetName().Version.ToString(3); } }
    internal const string Preferences = @"Software\CyanLink\Desktop";
    internal const string GitHubManifest = "https://raw.githubusercontent.com/cyanovo/CyanLink/main/updates/release.json";
    internal const string Registration = @"Software\Microsoft\Windows\CurrentVersion\Uninstall\CyanLink";
}
