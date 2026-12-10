using System.Runtime.InteropServices;
using System.Security.Principal;
using System.Text;
using Windows.Security.Credentials.UI;

namespace Cage.Windows;

// verifySystemAccount (user 12-11): Windows confirms the signed-in user in
// place of a forgotten Cage password, with Windows Hello, or with the
// Windows password where Hello is not set up. Only after that does the
// launcher ask the workload for a one-time proof (cage account-proof), which
// the page sends with the one action it was asked for. The page never sees
// the password, and cannot mint a proof itself.
internal static class SystemAccount
{
    private const int LogonInteractive = 2, LogonProviderDefault = 0;
    private const int ErrorCancelled = 1223, ErrorLogonFailure = 1326, ErrorAccountRestriction = 1327;
    private const int CredUiWinEnumerateCurrentUser = 0x200, CredPackProtectedCredentials = 0x1;

    private enum Outcome { Verified, Cancelled, Failed, Unavailable }

    private static bool busy;

    // Windows always has a way to ask: Hello, or the account's password. An
    // account without a password is verified by having none.
    public static object Status() => new { available = true };

    public static async Task<object> Verify(IntPtr window, string reason, Func<Task<string>> mintProof)
    {
        if (busy) return new { verified = false };
        busy = true;
        try
        {
            reason = reason.Trim();
            if (reason.Length is 0 or > 200) reason = "Cage lite";
            var outcome = await Hello(window, reason);
            if (outcome == Outcome.Unavailable) outcome = Password(window, reason);
            if (outcome == Outcome.Cancelled) return new { verified = false, cancelled = true };
            if (outcome != Outcome.Verified) return new { verified = false };
            return new { verified = true, proof = await mintProof() };
        }
        finally { busy = false; }
    }

    private static async Task<Outcome> Hello(IntPtr window, string reason)
    {
        try
        {
            if (await UserConsentVerifier.CheckAvailabilityAsync() != UserConsentVerifierAvailability.Available) return Outcome.Unavailable;
            // The window's own variant keeps the prompt in front of it.
            var result = await UserConsentVerifierInterop.RequestVerificationForWindowAsync(window, reason);
            return result switch
            {
                UserConsentVerificationResult.Verified => Outcome.Verified,
                UserConsentVerificationResult.Canceled => Outcome.Cancelled,
                UserConsentVerificationResult.RetriesExhausted => Outcome.Failed,
                _ => Outcome.Unavailable,
            };
        }
        catch (Exception error) when (error is COMException or InvalidOperationException or NotSupportedException)
        {
            _ = Backend.Report("Windows Hello unavailable for verifySystemAccount: " + error.Message);
            return Outcome.Unavailable;
        }
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct CredUiInfo
    {
        public int Size;
        public IntPtr Parent;
        public string Message;
        public string Caption;
        public IntPtr Banner;
    }

    [DllImport("credui.dll", CharSet = CharSet.Unicode)]
    private static extern int CredUIPromptForWindowsCredentials(ref CredUiInfo info, int authError, ref uint package, IntPtr inBuffer, uint inSize,
        out IntPtr outBuffer, out uint outSize, ref bool save, int flags);

    [DllImport("credui.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool CredUnPackAuthenticationBuffer(int flags, IntPtr buffer, uint size, StringBuilder user, ref int userSize,
        StringBuilder domain, ref int domainSize, StringBuilder password, ref int passwordSize);

    [DllImport("advapi32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool LogonUser(string user, string? domain, string password, int type, int provider, out IntPtr token);

    [DllImport("kernel32.dll")]
    private static extern bool CloseHandle(IntPtr handle);

    [DllImport("ole32.dll")]
    private static extern void CoTaskMemFree(IntPtr pointer);

    // The Windows password of the signed-in user, in Windows' own dialog, at
    // most three tries.
    private static Outcome Password(IntPtr window, string reason)
    {
        var info = new CredUiInfo { Size = Marshal.SizeOf<CredUiInfo>(), Parent = window, Message = reason, Caption = "Cage lite" };
        var error = 0;
        for (var attempt = 0; attempt < 3; attempt++)
        {
            uint package = 0;
            var save = false;
            var status = CredUIPromptForWindowsCredentials(ref info, error, ref package, IntPtr.Zero, 0, out var buffer, out var size, ref save, CredUiWinEnumerateCurrentUser);
            if (status == ErrorCancelled) return Outcome.Cancelled;
            if (status != 0) return Outcome.Failed;
            var user = new StringBuilder(514);
            var domain = new StringBuilder(338);
            var password = new StringBuilder(1024);
            int userSize = user.Capacity, domainSize = domain.Capacity, passwordSize = password.Capacity;
            bool unpacked;
            try { unpacked = CredUnPackAuthenticationBuffer(CredPackProtectedCredentials, buffer, size, user, ref userSize, domain, ref domainSize, password, ref passwordSize); }
            finally
            {
                // The packed buffer holds the password: wipe it before freeing.
                for (var i = 0; i < size; i++) Marshal.WriteByte(buffer, i, 0);
                CoTaskMemFree(buffer);
            }
            if (!unpacked) return Outcome.Failed;
            var outcome = Check(user.ToString(), domain.ToString(), password.ToString());
            password.Clear();
            if (outcome != Outcome.Failed) return outcome;
            error = ErrorLogonFailure;
        }
        return Outcome.Failed;
    }

    private static Outcome Check(string user, string domain, string password)
    {
        if (domain.Length == 0 && user.Contains('\\'))
        {
            var cut = user.IndexOf('\\');
            domain = user[..cut];
            user = user[(cut + 1)..];
        }
        using var current = WindowsIdentity.GetCurrent();
        if (LogonUser(user, domain.Length == 0 ? null : domain, password, LogonInteractive, LogonProviderDefault, out var token))
        {
            try
            {
                using var signedIn = new WindowsIdentity(token);
                // Another account's password does not stand for this one's.
                return signedIn.User is { } who && current.User is { } me && who.Equals(me) ? Outcome.Verified : Outcome.Failed;
            }
            finally { CloseHandle(token); }
        }
        // Windows refuses a network-style logon with an empty password: the
        // signed-in account has none, so there is nothing more to ask.
        if (Marshal.GetLastWin32Error() == ErrorAccountRestriction && password.Length == 0 && SameUser(user, domain, current))
            return Outcome.Verified;
        return Outcome.Failed;
    }

    private static bool SameUser(string user, string domain, WindowsIdentity current)
    {
        try
        {
            var account = new NTAccount(domain.Length == 0 ? user : domain + "\\" + user);
            return current.User is { } signedIn && account.Translate(typeof(SecurityIdentifier)).Equals(signedIn);
        }
        catch (IdentityNotMappedException) { return false; }
        catch (SystemException) { return false; }
    }
}
