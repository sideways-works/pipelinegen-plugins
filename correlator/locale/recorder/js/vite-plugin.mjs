// A Vite plugin for recording builds: each module of the app names itself
// when it runs, so locale-correlator can bind a slice to the keys the
// modules it ran name in their code, as well as to the keys it saw looked
// up. A branch that a clock, a random number or a count picks renders other
// keys on another day; the module's code names them all.
//
// Add it only to a recording build, behind the same flag as the hook:
//
//   plugins: [react(), ...(process.env.VITE_PIPELINEGEN_LOCALES ? [localeModules({ root })] : [])]
//
// `root` is the repository's root, modules are named from it. The line goes
// after the module's code, so no position in it moves and the build's
// source maps stay as they are.
import { relative, sep } from "node:path";

const script = /\.(?:[mc]?[jt]s|[jt]sx)$/;

export function localeModules({ root }) {
  return {
    name: "pipelinegen-locale-modules",
    enforce: "pre",
    transform(code, id) {
      const file = id.split("?")[0];
      if (id.startsWith("\0") || file.split(sep).includes("node_modules") || !script.test(file)) return null;
      const path = relative(root, file).split(sep).join("/");
      if (path.startsWith("../") || path === "..") return null;
      return { code: `${code}\n;globalThis.__pipelinegenLocalesModule?.(${JSON.stringify(path)});\n`, map: null };
    },
  };
}
