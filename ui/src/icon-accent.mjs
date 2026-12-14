// The main colour of an application's picture, for the glow, the dots and the
// bar of the veils on its page (environment-veil.css --veil-accent).

// accentOf: RGBA pixels to a colour: the average of the opaque pixels, each
// weighted by how saturated it is, so the picture's grey edges and white
// marks count for little. "" for a picture with almost no colour: its
// opaque pixels average under 5% saturation.
export function accentOf(data) {
  let r = 0, g = 0, b = 0, total = 0, opaque = 0;
  for (let i = 0; i + 3 < data.length; i += 4) {
    const alpha = data[i + 3] / 255;
    if (alpha < 0.5) continue;
    opaque++;
    const high = Math.max(data[i], data[i + 1], data[i + 2]), low = Math.min(data[i], data[i + 1], data[i + 2]);
    const weight = alpha * (high - low) / 255;
    r += data[i] * weight;
    g += data[i + 1] * weight;
    b += data[i + 2] * weight;
    total += weight;
  }
  if (!opaque || total < 0.05 * opaque) return "";
  const hex = (value) => Math.round(value / total).toString(16).padStart(2, "0");
  return `#${hex(r)}${hex(g)}${hex(b)}`;
}

// iconAccent: the main colour of the picture at src, or "" when it does not
// load or has no colour.
export function iconAccent(src, view = globalThis) {
  if (!src) return Promise.resolve("");
  return new Promise((resolve) => {
    const image = new view.Image();
    image.onload = () => {
      try {
        const canvas = view.document.createElement("canvas");
        canvas.width = canvas.height = 32;
        const context = canvas.getContext("2d", { willReadFrequently: true });
        context.drawImage(image, 0, 0, 32, 32);
        resolve(accentOf(context.getImageData(0, 0, 32, 32).data));
      } catch {
        resolve("");
      }
    };
    image.onerror = () => resolve("");
    image.src = src;
  });
}
