// Astro compiles its dev-server app in the background and stores the promise
// under this symbol; closing Vite before it settles disconnects the module
// runner's transport. https://github.com/sillcms/sill/issues/712
export async function astroDevServerReady(server: object): Promise<void> {
  const ready: unknown = Reflect.get(server, Symbol.for("astro.devServerAppReady"));
  if (!(ready instanceof Promise)) throw new Error("Astro dev-server readiness hook missing: astro.devServerAppReady");
  await ready;
}
