import { expect, test } from "bun:test";
import { crc32, inflateSync } from "node:zlib";
import { decodeBlurhash, placeholderSrc } from "./placeholder";

// Hashes the API's Go encoder made from 64x48 images: dark left and light
// right halves, and red top and blue bottom halves.
const leftDarkRightLight = "L~KUZk00Rj-;ofWBayj[fQfQfQfQ";
const redTopBlueBottom = "L^Iv%yo3fQo3|Tn~fQn~sRfQfQfQ";

const pixel = (pixels: Uint8Array, width: number, x: number, y: number) => Array.from(pixels.subarray(3 * (x + y * width), 3 * (x + y * width) + 3));

test("a blurhash from the API decodes to the image's layout", () => {
  const sides = decodeBlurhash(leftDarkRightLight, 32, 32);
  if (!sides) throw new Error("hash did not decode");
  expect(Math.max(...pixel(sides, 32, 0, 16))).toBeLessThan(100);
  expect(Math.min(...pixel(sides, 32, 31, 16))).toBeGreaterThan(190);

  const halves = decodeBlurhash(redTopBlueBottom, 32, 32);
  if (!halves) throw new Error("hash did not decode");
  const [topR = 0, , topB = 0] = pixel(halves, 32, 16, 0);
  const [bottomR = 0, , bottomB = 0] = pixel(halves, 32, 16, 31);
  expect(topR).toBeGreaterThan(topB + 100);
  expect(bottomB).toBeGreaterThan(bottomR + 100);
});

test("malformed blurhashes decode to nothing", () => {
  expect(decodeBlurhash("", 4, 4)).toBeNull();
  expect(decodeBlurhash(leftDarkRightLight.slice(0, -2), 4, 4)).toBeNull();
  expect(decodeBlurhash(leftDarkRightLight.replace("Z", "\""), 4, 4)).toBeNull();
});

// Reads an RGB PNG data URL back, checking each chunk's CRC.
function readPNG(url: string): { width: number; height: number; pixels: Uint8Array } {
  const prefix = "data:image/png;base64,";
  expect(url.startsWith(prefix)).toBe(true);
  const data = Buffer.from(url.slice(prefix.length), "base64");
  expect([...data.subarray(0, 8)]).toEqual([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  let at = 8;
  let width = 0;
  let height = 0;
  const idat: Buffer[] = [];
  while (at < data.length) {
    const length = data.readUInt32BE(at);
    const type = data.subarray(at + 4, at + 8).toString("latin1");
    const body = data.subarray(at + 8, at + 8 + length);
    expect(data.readUInt32BE(at + 8 + length)).toBe(crc32(data.subarray(at + 4, at + 8 + length)));
    if (type === "IHDR") {
      width = body.readUInt32BE(0);
      height = body.readUInt32BE(4);
      expect([body[8], body[9]]).toEqual([8, 2]);
    }
    if (type === "IDAT") idat.push(body);
    at += 12 + length;
  }
  const rows = inflateSync(Buffer.concat(idat));
  const pixels = new Uint8Array(width * height * 3);
  for (let y = 0; y < height; y++) {
    expect(rows[y * (width * 3 + 1)]).toBe(0);
    pixels.set(rows.subarray(y * (width * 3 + 1) + 1, (y + 1) * (width * 3 + 1)), y * width * 3);
  }
  return { width, height, pixels };
}

test("the placeholder is the blurhash as a PNG, else the dominant colour", () => {
  const blur = readPNG(placeholderSrc({ blurhash: leftDarkRightLight, dominant_color: "#0a0a0a" }) ?? "");
  expect([blur.width, blur.height]).toEqual([32, 32]);
  expect(blur.pixels).toEqual(decodeBlurhash(leftDarkRightLight, 32, 32) ?? new Uint8Array());

  const colour = readPNG(placeholderSrc({ blurhash: "broken", dominant_color: "#1E5Aa0" }) ?? "");
  expect([colour.width, colour.height, ...colour.pixels]).toEqual([1, 1, 0x1e, 0x5a, 0xa0]);

  expect(placeholderSrc({ dominant_color: "red" })).toBeUndefined();
  expect(placeholderSrc({})).toBeUndefined();
  expect(placeholderSrc(null)).toBeUndefined();
});

test("the placeholder of one image is drawn once", () => {
  let reads = 0;
  const image = {
    get blurhash() {
      reads += 1;
      return leftDarkRightLight;
    },
  };
  const drawn = placeholderSrc(image);
  const readsOnce = reads;
  expect(placeholderSrc(image)).toBe(drawn);
  expect(reads).toBe(readsOnce);
  expect(placeholderSrc({ blurhash: redTopBlueBottom })).not.toBe(drawn);
});
