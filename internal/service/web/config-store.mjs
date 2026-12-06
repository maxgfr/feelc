// All settings (including the LLM credential) are sealed with the shared PQBox store.
// The former plaintext record is removed only after the sealed replacement commits.
export function createConfigStore({ storage, sealed, legacyKey = "feelc.llm" }) {
  const record = "settings";
  let config = {};
  function valid(value) {
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    const out = {};
    for (const key of ["provider", "model", "baseURL", "apiKey"]) {
      if (typeof value[key] === "string") out[key] = value[key];
    }
    return out;
  }
  function legacy() {
    try { return valid(JSON.parse(storage.getItem(legacyKey) || "null")); }
    catch { return {}; }
  }
  function removeLegacy() {
    try { storage.removeItem(legacyKey); return true; } catch { return false; }
  }
  return {
    current: () => ({ ...config }),
    async load() {
      // Do not overwrite an unsupported sealed format or degrade to plaintext.
      const saved = await sealed.get(record);
      if (saved !== null) {
        config = valid(JSON.parse(saved));
        // A sealed record succeeded: the old plaintext copy is no longer needed.
        return removeLegacy();
      }
      const old = legacy();
      config = old;
      if (!Object.keys(old).length) return true;
      const committed = await sealed.set(record, JSON.stringify(old));
      return committed && removeLegacy();
    },
    async save(next) {
      config = valid(next);
      const committed = await sealed.set(record, JSON.stringify(config));
      return committed && removeLegacy();
    }
  };
}
