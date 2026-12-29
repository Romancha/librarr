import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { formatDate, useTranslation, type TranslationKey } from "./i18n";
type Value = string | number | boolean | null;
type Settings = Record<string, Value>;
interface Result {
  success: boolean;
  error?: string;
  version?: string;
}
interface Feedback {
  state: "testing" | "ok" | "error";
  text: string;
}
interface Source {
  name?: string;
  label?: string;
  enabled?: boolean;
  search_tab?: string;
  download_type?: string;
}
interface IntegrationDef {
  name: string;
  label: string;
  enabledKey?: string;
  requiredFields?: readonly string[];
  canTest: boolean;
  fields: readonly (readonly [string, TranslationKey])[];
}
// Each field is a setting and the key of its label.
const integrations: readonly IntegrationDef[] = [
  {
    name: "annas",
    label: "Anna’s Archive",
    enabledKey: "annas_archive_enabled",
    requiredFields: ["annas_archive_domain"],
    canTest: true,
    fields: [
      ["annas_archive_domain", "field_domain"],
      ["annas_archive_secret_key", "field_secret_key"],
    ],
  },
  {
    name: "flibusta",
    label: "Flibusta",
    enabledKey: "flibusta_enabled",
    requiredFields: ["flibusta_url"],
    canTest: true,
    fields: [["flibusta_url", "field_url"]],
  },
  {
    name: "booktracker",
    label: "BookTracker",
    enabledKey: "booktracker_enabled",
    requiredFields: ["booktracker_url", "booktracker_user", "booktracker_pass"],
    canTest: true,
    fields: [
      ["booktracker_url", "field_url"],
      ["booktracker_user", "label_username"],
      ["booktracker_pass", "label_password"],
    ],
  },
  {
    name: "zlibrary",
    label: "Z-Library",
    enabledKey: "zlibrary_enabled",
    requiredFields: ["zlibrary_email", "zlibrary_password"],
    canTest: true,
    fields: [
      ["zlibrary_url", "field_url"],
      ["zlibrary_email", "field_email"],
      ["zlibrary_password", "label_password"],
    ],
  },
  {
    name: "prowlarr",
    label: "Prowlarr",
    canTest: true,
    fields: [
      ["prowlarr_url", "field_url"],
      ["prowlarr_api_key", "field_api_key"],
    ],
  },
  {
    name: "qbittorrent",
    label: "qBittorrent",
    canTest: true,
    fields: [
      ["qb_url", "field_url"],
      ["qb_user", "label_username"],
      ["qb_pass", "label_password"],
      ["qb_category", "field_category"],
      ["qb_save_path", "field_save_path"],
      ["qb_audiobook_category", "field_audiobook_category"],
      ["qb_audiobook_save_path", "field_audiobook_save_path"],
    ],
  },
  {
    name: "transmission",
    label: "Transmission",
    canTest: true,
    fields: [
      ["transmission_url", "field_url"],
      ["transmission_user", "label_username"],
      ["transmission_pass", "label_password"],
    ],
  },
  {
    name: "sabnzbd",
    label: "SABnzbd",
    canTest: true,
    fields: [
      ["sabnzbd_url", "field_url"],
      ["sabnzbd_api_key", "field_api_key"],
      ["sabnzbd_category", "field_category"],
    ],
  },
  {
    name: "rtorrent",
    label: "rTorrent",
    canTest: true,
    fields: [
      ["rtorrent_url", "field_url"],
      ["rtorrent_user", "label_username"],
      ["rtorrent_pass", "label_password"],
      ["rtorrent_directory", "field_directory"],
    ],
  },
  {
    name: "audiobookshelf",
    label: "Audiobookshelf",
    canTest: true,
    fields: [
      ["abs_url", "field_url"],
      ["abs_token", "field_api_token"],
    ],
  },
  {
    name: "kavita",
    label: "Kavita",
    canTest: true,
    fields: [
      ["kavita_url", "field_url"],
      ["kavita_user", "label_username"],
      ["kavita_pass", "label_password"],
      ["kavita_api_key", "field_api_key"],
      ["kavita_ebook_library_id", "field_ebook_library_id"],
      ["kavita_manga_library_id", "field_manga_library_id"],
    ],
  },
  {
    name: "komga",
    label: "Komga",
    canTest: false,
    fields: [
      ["komga_url", "field_url"],
      ["komga_user", "label_username"],
      ["komga_pass", "label_password"],
    ],
  },
  {
    name: "calibre",
    label: "Calibre",
    canTest: false,
    fields: [
      ["calibre_url", "field_url"],
      ["calibre_library_path", "field_library_path"],
    ],
  },
];
const libraryPathFields = [
  ["ebook_dir", "field_ebook_dir"],
  ["audiobook_dir", "field_audiobook_dir"],
  ["manga_dir", "field_manga_dir"],
  ["incoming_dir", "field_incoming_dir"],
  ["audiobook_incoming_dir", "field_audiobook_incoming_dir"],
] as const;
const sourceToggleKeys: Record<string, string> = {
  webnovel: "webnovel_enabled",
  mangadex: "mangadex_enabled",
  tpb: "tpb_enabled",
  tpb_audiobook: "tpb_enabled",
};
const sourceIntegrationMap: Record<string, string> = {
  annas: "annas",
  annas_manga: "annas",
  flibusta: "flibusta",
  booktracker: "booktracker",
  booktracker_audiobook: "booktracker",
  zlibrary: "zlibrary",
};
const sharedToggleLabels: Record<string, string> = {
  tpb_enabled: "ThePirateBay",
  annas_archive_enabled: "Anna’s Archive",
  booktracker_enabled: "BookTracker",
};
const integrationByName: Record<string, IntegrationDef> = Object.fromEntries(
  integrations.map((def) => [def.name, def]),
);
function hasRequiredFields(def: IntegrationDef, settings: Settings): boolean {
  if (!def.requiredFields || def.requiredFields.length === 0) return true;
  return def.requiredFields.every(
    (key) => String(settings[key] ?? "").trim() !== "",
  );
}
const torrentClientLabels: Record<string, string> = {
  qbittorrent: "qBittorrent",
  transmission: "Transmission",
  rtorrent: "rTorrent",
};
const toggles = [
  ["scheduler_enabled", "s_sched_enabled"],
  ["scheduler_auto_download", "s_sched_auto_download"],
  ["auto_upgrade_enabled", "s_auto_upgrade"],
  ["upgrade_keep_old_files", "s_keep_old"],
  ["author_monitor_enabled", "s_authors_enabled"],
] as const;
const numbers = [
  ["scheduler_interval_hours", "s_sched_interval", 1],
  ["scheduler_min_score", "s_sched_min_score", 0],
  ["scheduler_item_delay_seconds", "s_sched_delay", 0],
] as const;
const importModes = ["move", "hardlink", "copy"] as const;
const searchTabs: Record<string, TranslationKey> = {
  main: "tab_ebooks",
  audiobook: "tab_audiobooks",
  manga: "tab_manga",
};
const box = "bg-slate-900 border border-slate-800 rounded-xl p-5 space-y-3";
const input =
  "block w-full min-w-0 bg-slate-800 border border-slate-700 rounded-lg px-3 py-2";
const button =
  "px-3 py-2 rounded-lg bg-indigo-600 text-white disabled:opacity-50";
const isSensitive = (key: string) => /pass|token|secret|api_key/.test(key);
export function GeneralSettings() {
  const { t, locale } = useTranslation();
  const [data, setData] = useState<Settings>({});
  const [serverData, setServerData] = useState<Settings>({});
  const [sources, setSources] = useState<Source[]>([]);
  const [config, setConfig] = useState<Record<string, unknown>>({});
  const [scheduler, setScheduler] = useState<{
    last_run?: string;
    last_result?: string;
  }>({});
  const [loaded, setLoaded] = useState(false);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [tests, setTests] = useState<Record<string, Feedback>>({});
  const [cardStatus, setCardStatus] = useState<Record<string, Feedback>>({});
  const savingRef = useRef(false);
  const loadGenRef = useRef(0);
  const serverDataRef = useRef<Settings>({});
  const dirtyKeysRef = useRef<Set<string>>(new Set());
  const cardEditSeqRef = useRef<Record<string, number>>({});
  const testSeqRef = useRef<Record<string, number>>({});
  const testAbortRef = useRef<Record<string, AbortController>>({});
  function commitServerData(next: Settings) {
    serverDataRef.current = next;
    setServerData(next);
  }
  function maskSubmittedValue(key: string, submitted: Value | undefined): Value {
    return isSensitive(key) &&
      typeof submitted === "string" &&
      submitted !== ""
      ? "--------"
      : (submitted ?? "");
  }
  function cancelTest(name: string) {
    testSeqRef.current[name] = (testSeqRef.current[name] || 0) + 1;
    testAbortRef.current[name]?.abort();
    delete testAbortRef.current[name];
  }
  async function load() {
    const gen = ++loadGenRef.current;
    const fresh = await api<Settings>("/api/settings");
    if (loadGenRef.current !== gen) return;
    commitServerData(fresh);
    setData((old) => {
      if (dirtyKeysRef.current.size === 0) return fresh;
      const merged: Settings = { ...fresh };
      for (const key of dirtyKeysRef.current) {
        if (key in old) merged[key] = old[key]!;
      }
      return merged;
    });
    setLoaded(true);
  }
  async function refreshRuntimeViews() {
    await Promise.all([
      api<Source[] | { sources: Source[] }>("/api/sources")
        .then((d) => setSources(Array.isArray(d) ? d : d.sources || []))
        .catch(() => {}),
      api<Record<string, unknown>>("/api/config")
        .then(setConfig)
        .catch(() => {}),
    ]);
  }
  useEffect(() => {
    void load().catch((e) => setError(String(e)));
    void api<Source[] | { sources: Source[] }>("/api/sources")
      .then((d) => setSources(Array.isArray(d) ? d : d.sources || []))
      .catch((e) => setError(String(e)));
    void api<Record<string, unknown>>("/api/config")
      .then(setConfig)
      .catch((e) => setError(String(e)));
    void api<{ status: { last_run?: string; last_result?: string } }>(
      "/api/scheduler/status",
    )
      .then((d) => setScheduler(d.status || {}))
      .catch((e) => setError(String(e)));
    return () => {
      for (const controller of Object.values(testAbortRef.current)) {
        controller.abort();
      }
      testAbortRef.current = {};
    };
  }, []);
  function edit(key: string, value: Value, card?: string) {
    dirtyKeysRef.current.add(key);
    setData((old) => ({ ...old, [key]: value }));
    if (card) {
      cardEditSeqRef.current[card] = (cardEditSeqRef.current[card] || 0) + 1;
      cancelTest(card);
      setCardStatus((old) => {
        if (!old[card]) return old;
        const next = { ...old };
        delete next[card];
        return next;
      });
      setTests((old) => {
        if (!old[card]) return old;
        const next = { ...old };
        delete next[card];
        return next;
      });
    }
  }
  async function save(
    name: string,
    payload: Settings,
    reload = false,
    card?: string,
  ) {
    if (savingRef.current || !loaded) return;
    savingRef.current = true;
    loadGenRef.current += 1;
    const editSeq = card ? cardEditSeqRef.current[card] || 0 : 0;
    const isCardEdited = () =>
      !!card && (cardEditSeqRef.current[card] || 0) !== editSeq;
    setBusy(card ? `integration:${card}` : name);
    setError("");
    setNotice("");
    if (card) {
      setCardStatus((old) => {
        const next = { ...old };
        delete next[card];
        return next;
      });
    }
    try {
      const result = await api<Result>("/api/settings", {
        method: "POST",
        body: JSON.stringify(payload),
      });
      if (!result.success)
        throw new Error(result.error || t("failed_save"));
      if (reload) {
        let fresh: Settings | null = null;
        try {
          fresh = await api<Settings>("/api/settings");
          commitServerData(fresh);
        } catch {
          fresh = null;
          const patchedServer: Settings = { ...serverDataRef.current };
          for (const key of Object.keys(payload)) {
            patchedServer[key] = maskSubmittedValue(key, payload[key]);
          }
          commitServerData(patchedServer);
        }
        setData((old) => {
          const editedNow = isCardEdited();
          const next: Settings = { ...old };
          if (fresh && "effective_import_mode" in fresh) {
            next.effective_import_mode = fresh.effective_import_mode ?? null;
          }
          if (!editedNow) {
            for (const key of Object.keys(payload)) {
              dirtyKeysRef.current.delete(key);
              if (fresh) {
                next[key] = fresh[key] ?? payload[key] ?? "";
              } else {
                next[key] = maskSubmittedValue(key, payload[key]);
              }
            }
          }
          return next;
        });
        await refreshRuntimeViews();
      } else if (!isCardEdited()) {
        const patchedServer: Settings = { ...serverDataRef.current };
        for (const key of Object.keys(payload)) {
          dirtyKeysRef.current.delete(key);
          patchedServer[key] = maskSubmittedValue(key, payload[key]);
        }
        commitServerData(patchedServer);
      }
      const savedText = t("settings_saved");
      setNotice(savedText);
      if (card && !isCardEdited()) {
        setCardStatus((old) => ({
          ...old,
          [card]: { state: "ok", text: savedText },
        }));
      }
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      if (card && !isCardEdited()) {
        setCardStatus((old) => ({
          ...old,
          [card]: { state: "error", text: msg },
        }));
      }
    } finally {
      savingRef.current = false;
      setBusy("");
    }
  }
  function buildCardPayload(
    fields: readonly (readonly [string, TranslationKey])[],
  ): Settings {
    const payload: Settings = {};
    for (const [key] of fields) {
      const val = data[key] ?? "";
      if (isSensitive(key) && val === "--------") continue;
      const serverVal = serverDataRef.current[key] ?? "";
      if (!dirtyKeysRef.current.has(key) && val === serverVal) continue;
      payload[key] = val;
    }
    return payload;
  }
  async function test(
    name: string,
    fields: readonly (readonly [string, TranslationKey])[],
  ) {
    cancelTest(name);
    const seq = testSeqRef.current[name]!;
    const controller = new AbortController();
    testAbortRef.current[name] = controller;
    setTests((old) => ({
      ...old,
      [name]: { state: "testing", text: t("testing") },
    }));
    try {
      const payload = Object.fromEntries(
        fields
          .filter(
            ([key]) =>
              data[key] !== undefined &&
              !(name === "annas" && key === "annas_archive_secret_key"),
          )
          .map(([key]) => [key, String(data[key] ?? "")]),
      );
      const result = await api<Result>(`/api/test/${name}`, {
        method: "POST",
        body: JSON.stringify(payload),
        signal: controller.signal,
      });
      if (testSeqRef.current[name] !== seq) return;
      const okText = result.version
        ? `${t("connected")} (${result.version})`
        : t("connected");
      setTests((old) => ({
        ...old,
        [name]: result.success
          ? { state: "ok", text: okText }
          : { state: "error", text: result.error || t("conn_error") },
      }));
    } catch (e) {
      if (testSeqRef.current[name] !== seq) return;
      setTests((old) => ({
        ...old,
        [name]: {
          state: "error",
          text: e instanceof Error ? e.message : String(e),
        },
      }));
    } finally {
      if (testAbortRef.current[name] === controller) {
        delete testAbortRef.current[name];
      }
    }
  }
  const effective = importModes.find(
    (mode) => mode === data.effective_import_mode,
  );
  const selectedTorrentClient = String(data.torrent_client ?? "");
  const resolvedTorrentClient =
    typeof config.torrent_client === "string" ? config.torrent_client : "";
  const activeTorrentClient = torrentClientLabels[resolvedTorrentClient] || "";
  const selectedTorrentLabel =
    torrentClientLabels[selectedTorrentClient] || selectedTorrentClient;
  return (
    <div className="space-y-4">
      {error && (
        <p role="alert" className="text-red-400">
          {error}
        </p>
      )}
      {notice && (
        <p role="status" className="text-emerald-400">
          {notice}
        </p>
      )}
      <section className={box}>
        <h3 className="text-lg font-semibold">{t("s_imports_title")}</h3>
        <label className="block">
          {t("import_mode")}
          <select
            id="setting-import_mode"
            className={input}
            value={String(data.import_mode ?? "")}
            disabled={!loaded || !!busy}
            onChange={(e) =>
              void save("import", { import_mode: e.target.value }, true)
            }
          >
            <option value="">{t("import_mode_auto")}</option>
            {importModes.map((mode) => (
              <option key={mode} value={mode}>
                {t(`import_mode_${mode}`)}
              </option>
            ))}
          </select>
        </label>
        <p
          id="import-mode-effective"
          className={
            effective === "move" && data.remove_torrent_after_import === false
              ? "text-amber-400"
              : "text-indigo-300"
          }
        >
          {data.import_mode === "" && effective
            ? `${t("import_mode_auto")} → ${t(`import_mode_${effective}`)}. `
            : ""}
          {effective && t(`import_desc_${effective}`)}
          {effective === "move" && data.remove_torrent_after_import === false
            ? ` ${t("import_move_warning")}`
            : ""}
        </p>
        <label className="block">
          <input
            id="remove-torrent-toggle"
            type="checkbox"
            checked={data.remove_torrent_after_import === true}
            disabled={!loaded || !!busy}
            onChange={(e) =>
              void save(
                "remove",
                { remove_torrent_after_import: e.target.checked },
                true,
              )
            }
          />{" "}
          {t("remove_torrents")}
        </label>
        <label className="block">
          <input
            id="file-org-toggle"
            type="checkbox"
            checked={data.file_org_enabled === true}
            disabled={!loaded || !!busy}
            onChange={(e) =>
              void save(
                "file_org",
                { file_org_enabled: e.target.checked },
                true,
              )
            }
          />{" "}
          {t("file_org_enabled")}
        </label>
        <label className="block">
          <input
            id="foreign-lang-filter-toggle"
            type="checkbox"
            checked={data.foreign_lang_filter === true}
            disabled={!loaded || !!busy}
            onChange={(e) =>
              void save(
                "filter",
                { foreign_lang_filter: e.target.checked },
                true,
              )
            }
          />{" "}
          {t("filter_non_english_desc")}
        </label>
        <form
          className="border-t border-slate-800 pt-3 space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            void save("paths", buildCardPayload(libraryPathFields), true, "paths");
          }}
        >
          <h4 className="font-semibold text-sm">{t("s_library_paths")}</h4>
          <p className="text-xs text-slate-400">{t("clear_field_hint")}</p>
          <div className="grid gap-3 sm:grid-cols-2">
            {libraryPathFields.map(([key, fieldLabel]) => (
              <label key={key} className="block text-sm">
                {t(fieldLabel)}
                <input
                  id={`setting-${key}`}
                  className={input}
                  type="text"
                  autoComplete="off"
                  value={String(data[key] ?? "")}
                  onChange={(e) => edit(key, e.target.value, "paths")}
                />
              </label>
            ))}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <button
              disabled={!loaded || !!busy}
              className={button}
              data-action="savePaths"
            >
              {busy === "integration:paths" ? t("saving") : t("save")}
            </button>
            {cardStatus.paths && (
              <span
                role={cardStatus.paths.state === "error" ? "alert" : "status"}
                className={
                  cardStatus.paths.state === "ok"
                    ? "text-sm text-emerald-400 break-words"
                    : "text-sm text-red-400 break-words"
                }
              >
                {cardStatus.paths.text}
              </span>
            )}
          </div>
        </form>
      </section>
      <section id="wanted-settings" className={box}>
        <h3 className="text-lg font-semibold">{t("s_wanted_title")}</h3>
        {toggles.map(([key, label]) => (
          <label key={key} className="block">
            <input
              id={`setting-${key}`}
              type="checkbox"
              checked={data[key] === true}
              onChange={(e) => edit(key, e.target.checked)}
            />{" "}
            {t(label)}
          </label>
        ))}
        <div className="grid gap-3 sm:grid-cols-3">
          {numbers.map(([key, label, min]) => (
            <label key={key}>
              {t(label)}
              <input
                id={`setting-${key}`}
                className={input}
                type="number"
                min={min}
                value={Number(data[key] ?? min)}
                onChange={(e) => edit(key, Number(e.target.value))}
              />
            </label>
          ))}
        </div>
        <button
          disabled={!loaded || !!busy}
          data-action="saveWantedSettings"
          className={button}
          onClick={() =>
            void save(
              "wanted",
              Object.fromEntries(
                [...toggles, ...numbers].map(([key]) => [
                  key,
                  data[key] ??
                    (toggles.some(([toggle]) => toggle === key) ? false : 0),
                ]),
              ),
            )
          }
        >
          {t("save")}
        </button>
        <p id="scheduler-status" className="text-sm text-slate-400">
          {scheduler.last_run
            ? `${formatDate(locale, scheduler.last_run, "short")} — ${scheduler.last_result || ""}`
            : ""}
        </p>
      </section>
      <section className={box}>
        <h3 className="text-lg font-semibold">{t("s_integrations")}</h3>
        <div className="space-y-1 max-w-sm">
          <label className="block text-sm">
            {t("field_torrent_client")}
            <select
              id="setting-torrent_client"
              className={input}
              value={selectedTorrentClient}
              disabled={!loaded || !!busy}
              onChange={(e) =>
                void save(
                  "torrent_client",
                  { torrent_client: e.target.value },
                  true,
                )
              }
            >
              <option value="">{t("torrent_client_auto")}</option>
              <option value="qbittorrent">qBittorrent</option>
              <option value="transmission">Transmission</option>
              <option value="rtorrent">rTorrent</option>
            </select>
          </label>
          {!selectedTorrentClient && activeTorrentClient && (
            <p className="text-xs text-indigo-300">
              {`${t("torrent_client_auto")} → ${activeTorrentClient}`}
            </p>
          )}
          {selectedTorrentClient &&
            resolvedTorrentClient !== selectedTorrentClient && (
              <p role="status" className="text-xs text-amber-400">
                {activeTorrentClient
                  ? t("torrent_client_fallback", {
                      selected: selectedTorrentLabel,
                      active: activeTorrentClient,
                    })
                  : t("torrent_client_unconfigured", {
                      selected: selectedTorrentLabel,
                    })}
              </p>
            )}
        </div>
        <div className="grid gap-4 md:grid-cols-2">
          {integrations.map((def) => {
            const { name, label, enabledKey, canTest, fields } = def;
            const testInfo = tests[name];
            const saveInfo = cardStatus[name];
            const isSavingCard = busy === `integration:${name}`;
            const isTestingCard = testInfo?.state === "testing";
            const savedReady = loaded && hasRequiredFields(def, serverData);
            const isToggleOn = !!enabledKey && data[enabledKey] === true;
            return (
              <form
                key={name}
                id={`integration-${name}`}
                className="border border-slate-700 rounded-lg p-4 space-y-3 min-w-0"
                onSubmit={(e) => {
                  e.preventDefault();
                  void save(
                    "integration",
                    buildCardPayload(fields),
                    true,
                    name,
                  );
                }}
              >
                <div className="flex items-center justify-between gap-2">
                  <h4 className="font-semibold">{label}</h4>
                  {enabledKey && (
                    <label className="flex items-center gap-1.5 text-sm">
                      <input
                        id={`setting-${enabledKey}`}
                        type="checkbox"
                        checked={isToggleOn}
                        disabled={!loaded || !!busy}
                        onChange={(e) =>
                          void save(
                            enabledKey,
                            { [enabledKey]: e.target.checked },
                            true,
                          )
                        }
                      />
                      {t("enabled")}
                    </label>
                  )}
                </div>
                {enabledKey && loaded && isToggleOn && !savedReady && (
                  <p role="status" className="text-xs text-amber-400">
                    {t("source_missing_fields")}
                  </p>
                )}
                {enabledKey && loaded && !isToggleOn && savedReady && (
                  <p role="status" className="text-xs text-slate-400">
                    {t("source_ready_to_enable")}
                  </p>
                )}
                {fields.map(([key, fieldLabel]) => (
                  <label key={key} className="block text-sm">
                    {t(fieldLabel)}
                    <input
                      id={`setting-${key}`}
                      className={input}
                      type={isSensitive(key) ? "password" : "text"}
                      autoComplete="off"
                      value={String(data[key] ?? "")}
                      onChange={(e) => edit(key, e.target.value, name)}
                    />
                  </label>
                ))}
                <div className="flex flex-wrap items-center gap-2">
                  <button
                    disabled={!loaded || !!busy}
                    className={button}
                    data-action="saveIntegration"
                    data-arg={name}
                  >
                    {isSavingCard ? t("saving") : t("save")}
                  </button>
                  {canTest && (
                    <button
                      type="button"
                      disabled={!loaded || isTestingCard || isSavingCard}
                      className={button}
                      data-action="testConnection"
                      data-arg={name}
                      onClick={() => void test(name, fields)}
                    >
                      {t("btn_test")}
                    </button>
                  )}
                  {saveInfo && (
                    <span
                      role={saveInfo.state === "error" ? "alert" : "status"}
                      className={
                        saveInfo.state === "ok"
                          ? "text-sm text-emerald-400 break-words"
                          : "text-sm text-red-400 break-words"
                      }
                    >
                      {saveInfo.text}
                    </span>
                  )}
                </div>
                {canTest && (
                  <p
                    role={testInfo?.state === "error" ? "alert" : "status"}
                    id={`test-${name}-status`}
                    className={
                      testInfo?.state === "ok"
                        ? "text-sm text-emerald-400 break-words empty:hidden"
                        : testInfo?.state === "error"
                          ? "text-sm text-red-400 break-words empty:hidden"
                          : "text-sm text-slate-400 break-words empty:hidden"
                    }
                  >
                    {testInfo?.text}
                  </p>
                )}
              </form>
            );
          })}
        </div>
      </section>
      <section className={box}>
        <h3 className="text-lg font-semibold">{t("s_search_sources")}</h3>
        <div id="sources-list" className="space-y-2">
          {sources.map((source, index) => {
            const integrationName = source.name
              ? sourceIntegrationMap[source.name]
              : undefined;
            const integrationDef = integrationName
              ? integrationByName[integrationName]
              : undefined;
            const integrationReady =
              !!integrationDef &&
              loaded &&
              hasRequiredFields(integrationDef, serverData);
            const directToggleKey = source.name
              ? sourceToggleKeys[source.name]
              : undefined;
            const toggleKey =
              directToggleKey ||
              (integrationDef && integrationReady
                ? integrationDef.enabledKey
                : undefined);
            const isEnabled =
              toggleKey && toggleKey in data
                ? data[toggleKey] === true
                : source.enabled !== false;
            const sharedLabel = toggleKey
              ? sharedToggleLabels[toggleKey]
              : undefined;
            return (
              <div
                key={source.name || index}
                className="flex gap-2 justify-between items-center"
              >
                <span>
                  {source.label || source.name}{" "}
                  <small>
                    {source.search_tab && source.search_tab in searchTabs
                      ? t(searchTabs[source.search_tab]!)
                      : source.search_tab || source.download_type}
                  </small>
                </span>
                {toggleKey ? (
                  <label
                    className="flex items-center gap-1.5 text-sm"
                    title={
                      sharedLabel
                        ? t("shared_toggle_hint", { source: sharedLabel })
                        : undefined
                    }
                  >
                    <input
                      id={`source-toggle-${source.name}`}
                      type="checkbox"
                      checked={isEnabled}
                      disabled={!loaded || !!busy}
                      onChange={(e) =>
                        void save(
                          toggleKey,
                          { [toggleKey]: e.target.checked },
                          true,
                        )
                      }
                    />
                    {isEnabled ? t("enabled") : t("disabled")}
                  </label>
                ) : loaded && integrationDef ? (
                  <button
                    type="button"
                    className="text-sm text-indigo-400 hover:text-indigo-300 underline"
                    onClick={() => {
                      const cardEl = document.getElementById(
                        `integration-${integrationDef.name}`,
                      );
                      cardEl?.scrollIntoView({
                        behavior: "smooth",
                        block: "center",
                      });
                      const firstMissing = integrationDef.requiredFields?.find(
                        (k) => String(data[k] ?? "").trim() === "",
                      );
                      if (firstMissing) {
                        document
                          .getElementById(`setting-${firstMissing}`)
                          ?.focus({ preventScroll: true });
                      } else {
                        cardEl
                          ?.querySelector<HTMLButtonElement>(
                            '[data-action="saveIntegration"]',
                          )
                          ?.focus({ preventScroll: true });
                      }
                    }}
                  >
                    {t("configure_source")}
                  </button>
                ) : (
                  <span>
                    {source.enabled === false ? t("disabled") : t("enabled")}
                  </span>
                )}
              </div>
            );
          })}
        </div>
      </section>
      <section className={box}>
        <h3 className="text-lg font-semibold">{t("s_configuration")}</h3>
        <div id="config-info">
          {Object.entries(config)
            .filter(
              ([key, value]) =>
                (key.endsWith("_url") && typeof value === "string") ||
                (typeof value === "object" && value !== null && "url" in value),
            )
            .map(([key, value]) => (
              <p className="flex flex-wrap justify-between gap-2" key={key}>
                <span>{key.replaceAll("_", " ")}</span>
                <span className="text-slate-400 break-all">
                  {typeof value === "string"
                    ? value
                    : String(
                        (value as { url: unknown }).url || t("not_configured"),
                      )}
                </span>
              </p>
            ))}
        </div>
      </section>
    </div>
  );
}
