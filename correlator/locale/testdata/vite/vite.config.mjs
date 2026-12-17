// A recording build marks each module with the recorder's Vite plugin; the
// production build has no plugin of it.
import { localeModules } from "./recorder/vite-plugin.mjs";

export default {
  // the recording build's maps take what ran back to the sources
  build: { sourcemap: Boolean(process.env.VITE_PIPELINEGEN_LOCALES) },
  plugins: process.env.VITE_PIPELINEGEN_LOCALES ? [localeModules({ root: import.meta.dirname })] : [],
};
