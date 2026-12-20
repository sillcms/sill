import { describe, expect, test } from "bun:test";
import { announcement, commandText } from "./copy-command";

describe("commandText", () => {
  test("drops line breaks at either end and keeps inner spaces", () => {
    expect(commandText("docker compose up\n")).toBe("docker compose up");
    expect(commandText("\r\ngo  install ./cmd/sill\r\n")).toBe("go  install ./cmd/sill");
    expect(commandText("echo 'a  b' ")).toBe("echo 'a  b' ");
  });
});

describe("announcement", () => {
  test("a repeated message differs so it is read again", () => {
    expect(announcement("Copied", "")).toBe("Copied");
    expect(announcement("Copied", "Copied")).toBe("Copied\u00A0");
    expect(announcement("Copied", "Copied\u00A0")).toBe("Copied");
  });
});
