// Image placeholders: the blurhash or dominant colour the API stores for an
// uploaded JPEG or PNG, turned into a small PNG data URL at render time so a
// theme can show it behind the image with no inline script or style.
import { deflateSync } from "node:zlib";

export type Placeholder = { blurhash?: string | null | undefined; dominant_color?: string | null | undefined };

const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~";
const size = 32;

function decode83(text: string): number {
  let value = 0;
  for (const char of text) value = value * 83 + digits.indexOf(char);
  return value;
}

const srgbToLinear = (value: number) => {
  const v = value / 255;
  return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
};

const linearToSrgb = (value: number) => {
  const v = Math.max(0, Math.min(1, value));
  return Math.trunc((v <= 0.0031308 ? v * 12.92 : 1.055 * v ** (1 / 2.4) - 0.055) * 255 + 0.5);
};

const signPow = (value: number, exp: number) => Math.sign(value) * Math.abs(value) ** exp;

// Decodes a blurhash (https://github.com/woltapp/blurhash) into width x height
// RGB pixels, or returns null when the hash is malformed.
export function decodeBlurhash(hash: string, width: number, height: number): Uint8Array | null {
  if (hash.length < 6 || [...hash].some((char) => !digits.includes(char))) return null;
  const sizeFlag = decode83(hash.slice(0, 1));
  const numY = Math.floor(sizeFlag / 9) + 1;
  const numX = (sizeFlag % 9) + 1;
  if (hash.length !== 4 + 2 * numX * numY) return null;
  const maxValue = (decode83(hash.slice(1, 2)) + 1) / 166;
  const colors: [number, number, number][] = [];
  const dc = decode83(hash.slice(2, 6));
  colors.push([srgbToLinear(dc >> 16), srgbToLinear((dc >> 8) & 255), srgbToLinear(dc & 255)]);
  for (let i = 1; i < numX * numY; i++) {
    const value = decode83(hash.slice(4 + i * 2, 6 + i * 2));
    const component = (q: number) => signPow((q - 9) / 9, 2) * maxValue;
    colors.push([component(Math.floor(value / 361)), component(Math.floor(value / 19) % 19), component(value % 19)]);
  }
  const pixels = new Uint8Array(width * height * 3);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      let r = 0;
      let g = 0;
      let b = 0;
      for (let j = 0; j < numY; j++) {
        for (let i = 0; i < numX; i++) {
          const basis = Math.cos((Math.PI * x * i) / width) * Math.cos((Math.PI * y * j) / height);
          const color = colors[i + j * numX] ?? [0, 0, 0];
          r += color[0] * basis;
          g += color[1] * basis;
          b += color[2] * basis;
        }
      }
      const at = 3 * (x + y * width);
      pixels[at] = linearToSrgb(r);
      pixels[at + 1] = linearToSrgb(g);
      pixels[at + 2] = linearToSrgb(b);
    }
  }
  return pixels;
}

const crcTable = Array.from({ length: 256 }, (_, n) => {
  let c = n;
  for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
  return c >>> 0;
});

function crc32(bytes: Uint8Array): number {
  let c = 0xffffffff;
  for (const byte of bytes) c = (crcTable[(c ^ byte) & 255] ?? 0) ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function chunk(type: string, data: Uint8Array): Buffer {
  const body = Buffer.concat([Buffer.from(type, "latin1"), data]);
  const out = Buffer.alloc(body.length + 8);
  out.writeUInt32BE(data.length, 0);
  body.copy(out, 4);
  out.writeUInt32BE(crc32(body), body.length + 4);
  return out;
}

// Encodes RGB pixels as an 8-bit truecolour PNG.
export function encodePNG(pixels: Uint8Array, width: number, height: number): Buffer {
  const header = Buffer.alloc(13);
  header.writeUInt32BE(width, 0);
  header.writeUInt32BE(height, 4);
  header[8] = 8;
  header[9] = 2;
  const rows = Buffer.alloc((width * 3 + 1) * height);
  for (let y = 0; y < height; y++) {
    Buffer.from(pixels.subarray(y * width * 3, (y + 1) * width * 3)).copy(rows, y * (width * 3 + 1) + 1);
  }
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", header),
    chunk("IDAT", deflateSync(rows)),
    chunk("IEND", new Uint8Array()),
  ]);
}

const drawn = new WeakMap<Placeholder, string | undefined>();

// Returns a PNG data URL of the blurhash, or of the dominant colour when there
// is no usable blurhash, or undefined when the image has neither. An image
// object is drawn once, however many components ask for its placeholder.
export function placeholderSrc(placeholder?: Placeholder | null): string | undefined {
  if (!placeholder) return undefined;
  if (!drawn.has(placeholder)) drawn.set(placeholder, draw(placeholder));
  return drawn.get(placeholder);
}

function draw(placeholder: Placeholder): string | undefined {
  const pixels = placeholder.blurhash ? decodeBlurhash(placeholder.blurhash, size, size) : null;
  if (pixels) return `data:image/png;base64,${encodePNG(pixels, size, size).toString("base64")}`;
  const color = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(placeholder.dominant_color ?? "");
  if (!color) return undefined;
  const rgb = Uint8Array.from(color.slice(1), (hex) => parseInt(hex, 16));
  return `data:image/png;base64,${encodePNG(rgb, 1, 1).toString("base64")}`;
}
