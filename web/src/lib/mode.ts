// OUTPUT=static keeps the whole-site export; every other value (including an
// unset variable) selects the host-agnostic server renderer.
export const outputMode = process.env.OUTPUT === "static" ? "static" : "server";
export const isStaticOutput = outputMode === "static";
