// Plain JavaScript so start.mjs can check the policy before the Astro server
// loads any page or middleware module.

/** @typedef {{ search: boolean, input: boolean, train: boolean }} AIPolicy */

/**
 * Reads the AI usage policy from environment variables. An unset or empty
 * variable takes its default; any value other than "yes" or "no" throws.
 *
 * @param {Record<string, string | undefined>} env
 * @returns {AIPolicy}
 */
export function parseAIPolicyEnv(env) {
  return {
    search: setting(env, "SITE_AI_SEARCH", "yes"),
    input: setting(env, "SITE_AI_INPUT", "yes"),
    train: setting(env, "SITE_AI_TRAIN", "no"),
  };
}

/**
 * @param {Record<string, string | undefined>} env
 * @param {string} name
 * @param {"yes" | "no"} fallback
 */
function setting(env, name, fallback) {
  const value = env[name] || fallback;
  if (value !== "yes" && value !== "no") {
    throw new Error(`${name} must be "yes" or "no"`);
  }
  return value === "yes";
}
