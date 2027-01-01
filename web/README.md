# Firestorm RCON Commander: web UI

Vue 3, TypeScript (strict), Tailwind CSS 4, vue-router, vue-i18n, Pinia, lucide icons.

```
npm ci
npm run dev        # Vite on :5173, proxies /api to 127.0.0.1:8790
npm run dev:mock   # whole API in memory in the browser (~130 fake servers), login with any password
npm run format && npm run lint && npm run typecheck && npm test && npm run i18n:check && npm run build   # output in web/dist
```

- `src/api`: typed client for `docs/api.md`. Writes send `X-Panel: 1`. SSE streams reconnect with backoff; the log resumes from the last `seq`.
- `src/mock`: mock transport, loaded only behind `VITE_MOCK=1` and absent from production bundles.
- `src/lib/masker.ts` and `components/Sensitive.vue`: privacy mode (eye button, Alt+P). Never render IP, HWID, UUID or SteamID any other way.
- `src/locales`: en (source) and the other languages of `src/i18n/languages.json`. `npm run i18n:check` fails on missing or extra keys, placeholder mismatches and unknown keys in code. Keys built at runtime are listed in `scripts/i18n-dynamic.mjs`.
- Colours are tokens in `src/style.css` (see `docs/contrast.md`). Screenshots for the README (only mock data): `../docs/screenshots`.
