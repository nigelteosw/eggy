import { useCallback, useEffect, useState } from "react";
import { CommandResult, ConfigSection, getConfig, setConfig } from "../lib/api";

export function useConfigSection(section: ConfigSection) {
  const [result, setResult] = useState<CommandResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  const load = useCallback(() => {
    getConfig(section)
      .then(setResult)
      .catch((err) => {
        setError(err instanceof Error ? err.message : "Failed to load");
      });
  }, [section]);

  useEffect(() => {
    load();
  }, [load]);

  const save = useCallback(
    async (values: Record<string, string>) => {
      setSaving(true);
      setError(null);
      try {
        const saved = await setConfig(section, values);
        setResult(saved);
        load();
        return saved;
      } catch (err) {
        setError(err instanceof Error ? err.message : "Failed to save");
        return null;
      } finally {
        setSaving(false);
      }
    },
    [section, load],
  );

  return { result, error, saving, save, load };
}
