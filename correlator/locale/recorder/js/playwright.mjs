// The Playwright fixture: it records, per spec file, every probe the app's
// i18next instances made in a test's pages, into <out>/<spec file>/.
//
// The app records only in a build that calls the hook, behind a build-time
// flag production builds compile out:
//
//   if (import.meta.env.VITE_PIPELINEGEN_LOCALES)
//     globalThis.__pipelinegenLocales?.(i18n, "apps/web/src/locales");
//
// A document matching `expect` that never called the hook by its load event
// was built without the flag, and the slice can't tell.
//
// A build with vite-plugin.mjs's localeModules() also names each of its
// modules as it runs, through __pipelinegenLocalesModule, so the keys a
// module names in its code bind the slice too, whichever branch ran.
import { mkdirSync, writeFileSync, existsSync } from "node:fs";
import { join, posix, relative, resolve, sep } from "node:path";
import { localeKeysCore } from "./core.mjs";

const BINDING = "__pipelinegenLocaleKeys";

/** The script every page runs first: the core, and the hook the app calls. */
function initScript(expect) {
  return `(() => {
  if (globalThis.__pipelinegenLocales) return;
  const send = (r) => { try { globalThis.${BINDING}(r); } catch (e) {} };
  const core = (${localeKeysCore.toString()})(send);
  let called = false;
  globalThis.__pipelinegenLocales = (i18n, catalog) => { called = true; core.install(i18n, catalog); };
  globalThis.__pipelinegenLocalesModule = (path) => core.module(path);
  const expect = ${JSON.stringify(expect)}.map((s) => new RegExp(s));
  addEventListener("load", () => {
    if (!called && expect.some((re) => re.test(location.href)))
      send({ cant: "the page " + location.origin + location.pathname + " loaded the app without the recorder (a build without VITE_PIPELINEGEN_LOCALES)" });
  });
})();`;
}

class Recorder {
  constructor(opt) {
    this.opt = opt;
    this.records = [];
    this.seen = new Set();
    // every context a test opened, its own and any it made itself
    this.contexts = new Set();
    this.bound = new WeakSet();
    this.parts = 0;
    this.script = initScript((opt.expect ?? []).map((e) => (e instanceof RegExp ? e.source : String(e))));
  }

  async track(context) {
    if (this.bound.has(context)) return;
    this.bound.add(context);
    this.contexts.add(context);
    context.on("close", () => this.contexts.delete(context));
    await context.exposeBinding(BINDING, (_source, r) => {
      const s = JSON.stringify(r);
      if (this.seen.has(s)) return;
      this.seen.add(s);
      this.records.push(r);
    });
    await context.addInitScript({ content: this.script });
  }

  /**
   * A round trip through each open page of every context the test used
   * delivers the records it sent before, so none count to the next test.
   */
  async flush() {
    for (const c of this.contexts) for (const p of c.pages()) await p.evaluate(() => 0).catch(() => {});
  }

  /** Writes what the test's pages recorded as one file of the spec file's directory. */
  async write(file) {
    await this.flush();
    const slice = relative(resolve(this.opt.root), file).split(sep).join(posix.sep);
    const dir = join(this.opt.out, slice);
    mkdirSync(dir, { recursive: true });
    const head = { recorder: "locale-keys", version: 2, runtime: "browser", pid: process.pid };
    const lines = [head, ...this.records, { end: true }].map((r) => JSON.stringify(r));
    for (;;) {
      this.parts++;
      const name = join(dir, `locale-keys.browser-${process.pid}-${this.parts}.jsonl`);
      if (existsSync(name)) continue;
      writeFileSync(name, `${lines.join("\n")}\n`, { flag: "wx" });
      break;
    }
    this.records = [];
    this.seen = new Set();
  }
}

/**
 * Extends a Playwright `test` with the recording. Options: `out`, where
 * to write (unset records nothing); `root`, the repository's root, spec
 * files named from it; `expect`, addresses (RegExp or its source) of the
 * app's documents, each of which must call the hook.
 */
export function withLocaleKeys(base, opt) {
  return base.extend({
    _localeKeys: [
      async ({}, use) => {
        await use(opt.out ? new Recorder(opt) : undefined);
      },
      { scope: "worker" },
    ],
    browser: [
      async ({ browser, _localeKeys }, use) => {
        if (_localeKeys) {
          const newContext = browser.newContext.bind(browser);
          browser.newContext = async (options) => {
            const c = await newContext(options);
            await _localeKeys.track(c);
            return c;
          };
          const newPage = browser.newPage.bind(browser);
          browser.newPage = async (options) => {
            const p = await newPage(options);
            await _localeKeys.track(p.context());
            return p;
          };
        }
        await use(browser);
      },
      { scope: "worker" },
    ],
    context: async ({ context, _localeKeys }, use) => {
      await _localeKeys?.track(context);
      await use(context);
      // before Playwright closes it
      await _localeKeys?.flush();
    },
    // every test writes its file, also one that opened its contexts itself
    // and never used the test's own
    _localeKeysTest: [
      async ({ _localeKeys }, use, info) => {
        await use(undefined);
        await _localeKeys?.write(info.file);
      },
      { auto: true },
    ],
  });
}
