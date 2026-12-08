// deviceLabel turns a browser's User-Agent into what a person recognises in a
// list of where they are signed in: "Safari on iPhone", "Chrome on Windows".
// It reads only the few markers that tell common browsers and systems apart;
// anything it cannot place still says something rather than nothing.
export function deviceLabel(userAgent: string): string {
  const ua = userAgent.trim();
  if (ua === "") return "Unknown device";
  return `${browserOf(ua)} on ${systemOf(ua)}`;
}

function browserOf(ua: string): string {
  // Order matters: Edge and Opera also say Chrome, and Chrome also says Safari.
  if (/Edg(e|A|iOS)?\//.test(ua)) return "Edge";
  if (/OPR\/|Opera/.test(ua)) return "Opera";
  if (/Firefox\/|FxiOS\//.test(ua)) return "Firefox";
  if (/Chrome\/|CriOS\//.test(ua)) return "Chrome";
  if (/Safari\//.test(ua)) return "Safari";
  if (/^curl\//.test(ua)) return "curl";
  return "A browser";
}

function systemOf(ua: string): string {
  if (/iPhone/.test(ua)) return "iPhone";
  if (/iPad/.test(ua)) return "iPad";
  if (/Android/.test(ua)) return "Android";
  if (/Mac OS X|Macintosh/.test(ua)) return "Mac";
  if (/Windows/.test(ua)) return "Windows";
  if (/CrOS/.test(ua)) return "ChromeOS";
  if (/Linux/.test(ua)) return "Linux";
  return "an unknown system";
}

// How a session began, in words.
export function signInMethodLabel(method: string): string {
  switch (method) {
    case "password":
      return "Signed in with a password";
    case "environment":
      return "Signed in with the deployment's credentials";
    case "telegram_link":
      return "Signed in from a Telegram link";
    default:
      return "Signed in";
  }
}
