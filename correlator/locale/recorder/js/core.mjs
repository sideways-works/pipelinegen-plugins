// The recorder's core: it wraps an i18next resource store so every probe,
// misses included, becomes one record. It runs in Node and in the browser
// (an init script built from this function's source), so it uses nothing but
// the language. i18next probes the store for every key form, fallback
// language and namespace it tries, which is exactly what a text depends on.
export function localeKeysCore(sink) {
  const seen = new Set();
  const put = (r) => {
    const s = JSON.stringify(r);
    if (seen.has(s)) return;
    seen.add(s);
    sink(r);
  };
  const patched = new WeakSet();

  // the keys a translator is resolving, innermost last: a probe of one of
  // their plural or context forms is recorded as the key itself, since the
  // count or the context, not the code, picks the form
  const resolving = [];
  const baseOf = (k) => {
    const top = resolving[resolving.length - 1];
    if (!top || typeof k !== "string") return k;
    let best;
    for (const b of top.keys) {
      if (k !== b && !top.seps.some((s) => k.startsWith(b + s))) continue;
      if (best === undefined || b.length > best.length) best = b;
    }
    return best ?? k;
  };

  // a key's parts joined by dots, as locale-sbom names a key
  const norm = (key, sep) => {
    if (Array.isArray(key)) return key.map(String).join(".");
    if (typeof key !== "string") return null;
    if (typeof sep === "string" && sep !== "" && sep !== ".") return key.split(sep).join(".");
    return key;
  };

  // one probe of the store: targets(store, lng, ns) names the catalog
  // records it stands for ({c, l, n} or {f})
  const probe = (store, targets, lng, ns, key, options, presence) => {
    if (typeof lng === "string" && lng.includes(".") && ns === undefined && key === undefined) {
      const parts = lng.split(".");
      lng = parts[0];
      ns = parts[1];
      key = parts.length > 2 ? parts.slice(2).join(".") : undefined;
    }
    if (typeof lng !== "string" || typeof ns !== "string") return;
    const sep =
      options && options.keySeparator !== undefined
        ? options.keySeparator
        : store.options && store.options.keySeparator !== undefined
          ? store.options.keySeparator
          : ".";
    for (const t of targets(store, lng, ns)) {
      if (presence || key === undefined || key === null || key === "") {
        put(presence ? { ...t, has: true } : { ...t, k: "" });
        continue;
      }
      const k = norm(key, sep);
      if (k === null) put({ cant: `a lookup with a key of type ${typeof key}` });
      else put({ ...t, k: baseOf(k) });
    }
  };

  const wrap = (target, targets) => {
    if (patched.has(target)) return;
    patched.add(target);
    const get = target.getResource;
    const has = target.hasResourceBundle;
    const byLang = target.getDataByLanguage;
    let checking = 0;
    target.getResource = function (lng, ns, key, options) {
      const value = get.apply(this, arguments);
      try {
        probe(this, targets, lng, ns, key, options, checking > 0);
      } catch (e) {
        put({ cant: `recording a lookup failed: ${e}` });
      }
      return value;
    };
    if (typeof has === "function") {
      target.hasResourceBundle = function () {
        checking++;
        try {
          return has.apply(this, arguments);
        } finally {
          checking--;
        }
      };
    }
    if (typeof byLang === "function") {
      // i18next reads a language's bundles to see that it has any: a
      // check that each is there, not a read of their keys
      target.getDataByLanguage = function (lng) {
        const data = byLang.apply(this, arguments);
        try {
          for (const ns of Object.keys(data || {})) probe(this, targets, lng, ns, undefined, undefined, true);
        } catch (e) {
          put({ cant: `recording a lookup failed: ${e}` });
        }
        return data;
      };
    }
  };

  // wraps a translator's resolve, which tries each form of each key it is
  // given; the keys are named as the store's probes name them: no
  // namespace prefix, parts joined by dots
  const wrapTranslator = (tr) => {
    if (!tr || patched.has(tr) || typeof tr.resolve !== "function") return;
    patched.add(tr);
    const resolve = tr.resolve;
    tr.resolve = function (keys, opt) {
      const o = { ...(this.options || {}), ...(opt || {}) };
      const nsSep = o.nsSeparator === undefined ? ":" : o.nsSeparator;
      const list = [];
      for (const k of Array.isArray(keys) ? keys : [keys]) {
        if (typeof k !== "string") continue;
        let key = k;
        if (typeof nsSep === "string" && nsSep !== "" && key.includes(nsSep)) key = key.slice(key.indexOf(nsSep) + nsSep.length);
        const n = norm(key, o.keySeparator);
        if (n !== null) list.push(n);
      }
      const seps = [...new Set([o.pluralSeparator ?? "_", o.contextSeparator ?? "_"])].filter((s) => typeof s === "string" && s !== "");
      resolving.push({ keys: list, seps });
      try {
        return resolve.apply(this, arguments);
      } finally {
        resolving.pop();
      }
    };
  };

  // assigned(obj, name, then): calls then with obj[name] now and whenever
  // it is assigned again (init assigns the store and the translator)
  const assigned = (obj, name, then) => {
    if (obj[name]) {
      then(obj[name]);
      return;
    }
    let v;
    Object.defineProperty(obj, name, {
      configurable: true,
      enumerable: true,
      get: () => v,
      set: (x) => {
        v = x;
        if (x) then(x);
      },
    });
  };

  // install(i18n, catalog): every lookup of this instance is one of the
  // catalog's (its directory from the repository's root), each language
  // and namespace named as the catalog's files are
  const install = (i18n, catalog) => {
    if (typeof catalog !== "string" || catalog === "") {
      put({ cant: "the app's i18n hook was called without the catalog's directory" });
      return;
    }
    put({ c: catalog, load: true });
    const targets = (_store, lng, ns) => [{ c: catalog, l: lng, n: ns }];
    // init assigns both: wrap them then, before the first lookup
    assigned(i18n, "store", (s) => wrap(s, targets));
    assigned(i18n, "translator", wrapTranslator);
  };

  // a module of the app ran in the page (a build that marks its modules)
  const module = (path) => {
    if (typeof path === "string" && path !== "") put({ m: path });
  };

  const reset = () => seen.clear();

  return { install, wrap, wrapTranslator, module, put, reset };
}
