using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Security.Cryptography.X509Certificates;

namespace Cage.Windows;

// This computer does not trust the release certificate that signed the running
// App: it refuses the signature of every update as well.
internal sealed class PublisherNotTrustedException(string message) : IOException(message);

internal sealed class SignatureDamagedException(string message) : IOException(message);

internal static class Authenticode
{
    // Pinned Cage lite release publisher identity: the self-signed code signing
    // certificate in packaging/windows/cage-lite-signing.cer (SHA-256 of its
    // SubjectPublicKeyInfo). Used only when an eligible unsigned source build
    // opts to upgrade in-place to a signed release; signed installations
    // always pin to their own running signature. Upstream releases carry a
    // different publisher and are refused.
    public const string OfficialPublisherKey = "17068FB7C318F6F627AC8319741EF78BA8D6EAD9DDDAC1831207C1059338E451";
    public const string OfficialPublisherOrganization = "CN\ngege-tlph";

    private static readonly Lazy<(string Key, string Organization)> Own = new(() => Identity(Environment.ProcessPath!, currentApp: true));

    public static string OwnPublisher() => Identity(Environment.ProcessPath!, currentApp: true).Key;

    public static string Publisher(string path) => Identity(path, currentApp: false).Key;

    // Key identifies one certificate. Organization is the publisher Windows
    // verified in the subject, which stays the same when a certificate is
    // renewed with a new key.
    private static (string Key, string Organization) Identity(string path, bool currentApp)
    {
        UpdatePolicy.PlainPath(path);
        var file = new TrustFile { Size = (uint)Marshal.SizeOf<TrustFile>(), Path = path };
        var memory = Marshal.AllocHGlobal(Marshal.SizeOf<TrustFile>());
        try
        {
            Marshal.StructureToPtr(file, memory, false);
            var data = new TrustData {
                Size = (uint)Marshal.SizeOf<TrustData>(), UiChoice = 2, UnionChoice = 1,
                File = memory, StateAction = 1,
                // Verification must not make a direct network request around the
                // selected Cage proxy. Windows uses its existing trust cache.
                ProviderFlags = 0x1000,
            };
            var action = new Guid("00AAC56B-CD44-11D0-8CC2-00C04FC295EE");
            var result = WinVerifyTrust(new IntPtr(-1), ref action, ref data);
            data.StateAction = 2; _ = WinVerifyTrust(new IntPtr(-1), ref action, ref data);
            if (result != 0)
            {
                if (currentApp)
                    throw OwnSignatureFailure(path, unchecked((uint)result), OfficialPublisherKey);
                throw new IOException($"Windows 验证不了安装包的签名（0x{unchecked((uint)result):X8}）");
            }
            return Signer(path);
        }
        finally { Marshal.DestroyStructure<TrustFile>(memory); Marshal.FreeHGlobal(memory); }
    }

    // The certificate in the file's signature. It says nothing about the
    // signature's validity, which only WinVerifyTrust does.
    private static (string Key, string Organization) Signer(string path)
    {
#pragma warning disable SYSLIB0057
        using var signed = X509Certificate.CreateFromSignedFile(path);
        using var certificate = new X509Certificate2(signed);
#pragma warning restore SYSLIB0057
        return (Convert.ToHexString(SHA256.HashData(certificate.PublicKey.ExportSubjectPublicKeyInfo())), UpdatePolicy.PublisherOrganization(certificate.SubjectName));
    }

    // Why the running App's own signature did not verify. Every result still
    // refuses it; the kinds only decide what the update offers instead. An
    // App without a signature stays the plain IOException.
    internal static IOException OwnSignatureFailure(string path, uint result, string release)
    {
        var message = $"当前程序的签名无法验证（0x{result:X8}）";
        switch (result)
        {
            // CERT_E_UNTRUSTEDROOT, CERT_E_CHAINING, TRUST_E_SUBJECT_NOT_TRUSTED
            // and TRUST_E_EXPLICIT_DISTRUST: Windows does not trust the
            // certificate. The release's own key makes this a release build,
            // never the name in the certificate.
            case 0x800B0109 or 0x800B010A or 0x800B0004 or 0x800B0111:
                try { if (string.Equals(Signer(path).Key, release, StringComparison.Ordinal)) return new PublisherNotTrustedException(message); }
                catch (Exception error) when (error is IOException or CryptographicException or UnauthorizedAccessException) { }
                break;
            // TRUST_E_BAD_DIGEST: the file changed after it was signed.
            case 0x80096010: return new SignatureDamagedException(message);
        }
        return new IOException(message);
    }

    // A file matches when it carries the expected certificate key, or when the
    // running App carries that key and Windows trusts the file's signature for
    // the same verified organization. The second case keeps updates working
    // after the signing certificate is renewed.
    public static void SamePublisher(string path, string expected)
    {
        var actual = Identity(path, currentApp: false);
        if (string.Equals(actual.Key, expected, StringComparison.Ordinal)) return;
        if (string.Equals(expected, OfficialPublisherKey, StringComparison.Ordinal) &&
            string.Equals(actual.Organization, OfficialPublisherOrganization, StringComparison.Ordinal)) return;
        try
        {
            var own = Own.Value;
            if (string.Equals(own.Key, expected, StringComparison.Ordinal) && own.Organization.Length != 0 &&
                string.Equals(actual.Organization, own.Organization, StringComparison.Ordinal)) return;
        }
        catch (Exception error) when (error is IOException or CryptographicException or UnauthorizedAccessException) { }
        throw new IOException("安装包的发布者与当前 Cage lite 不一致");
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct TrustFile { public uint Size; [MarshalAs(UnmanagedType.LPWStr)] public string Path; public IntPtr Handle; public IntPtr KnownSubject; }
    [StructLayout(LayoutKind.Sequential)]
    private struct TrustData {
        public uint Size; public IntPtr PolicyCallback, SipClient;
        public uint UiChoice, RevocationChecks, UnionChoice; public IntPtr File;
        public uint StateAction; public IntPtr StateData, UrlReference;
        public uint ProviderFlags, UiContext; public IntPtr SignatureSettings;
    }
    [DllImport("wintrust.dll", ExactSpelling = true, PreserveSig = true)]
    private static extern int WinVerifyTrust(IntPtr window, ref Guid action, ref TrustData data);
}
