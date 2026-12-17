import { expect, test } from "bun:test";
import { base32Decode, totpCode } from "./totp.ts";

test("base32Decode reads the authenticator setup-key alphabet without padding", () => {
  expect(base32Decode("JBSW Y3DP EHPK 3PXP").toString("hex")).toBe("48656c6c6f21deadbeef");
});

test("totpCode matches the RFC 6238 SHA-1 test value", () => {
  // The RFC vector is eight digits; its low six digits are the app's six-digit code.
  expect(totpCode("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", 59_000)).toBe("287082");
});
