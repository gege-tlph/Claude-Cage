using System.Globalization;
using System.Text.Json;

namespace Cage.Windows;

internal static class InterfaceLanguage
{
    private static Dictionary<string, string> messages = new();

    // executable: a backend other than this App's own, for the update helper.
    public static async Task Refresh(string? executable = null)
    {
        try
        {
            var (exit, data) = await Backend.JsonAt(executable ?? Backend.Executable, ["interface-language", "--json"], deadline: TimeSpan.FromSeconds(3)).ConfigureAwait(false);
            if (exit == 0 && data.TryGetProperty("messages", out var value))
                messages = value.Deserialize<Dictionary<string, string>>() ?? new();
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or OperationCanceledException or JsonException or System.ComponentModel.Win32Exception)
        {
            // An incomplete installation can still display the recovery UI.
        }
    }

    // The same choice without the backend, which an interrupted installation
    // may not have (internal/uilocale: Load, Match and native.json).
    public static void UseBuiltIn()
    {
        var language = "system";
        try
        {
            using var preference = JsonDocument.Parse(File.ReadAllText(Path.Combine(Backend.Root, "interface-language.json")));
            language = preference.RootElement.Text("language");
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or JsonException or InvalidOperationException) { }
        if (language is not ("zh-CN" or "en")) language = CultureInfo.CurrentUICulture.TwoLetterISOLanguageName == "zh" ? "zh-CN" : "en";
        using var catalog = typeof(InterfaceLanguage).Assembly.GetManifestResourceStream("Cage.NativeMessages.json");
        var languages = catalog == null ? null : JsonSerializer.Deserialize<Dictionary<string, Dictionary<string, string>>>(catalog);
        messages = languages?.GetValueOrDefault(language) ?? new();
    }

    public static string Text(string source) => messages.GetValueOrDefault(source, source);

    // Translations are whole sentences; only the {0} detail is inserted, so word order, spacing and punctuation stay per-language.
    public static string Format(string source, string detail) => Text(source).Replace("{0}", detail);
}
