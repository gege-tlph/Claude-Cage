// withHttps reads a web address as typed: a bare host ("bing.com",
// "mail.example.com/inbox") is an HTTPS site; an address with a scheme of
// its own is left as it is, for the backend to take or refuse. The fields
// are plain text (inputMode url): the browser's own check of a URL field
// refused "bing.com" in a bubble of its own, in the language of Windows
// rather than of Cage (UI scan 12-14).
export const withHttps = (value) => {
  const text = String(value ?? "").trim();
  return !text || text.includes("://") ? text : `https://${text}`;
};
