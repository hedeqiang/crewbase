// typescript-eslint 8.x parses through the classic TypeScript JS API and
// declares `typescript >=4.8.4 <6.1.0` as a peer. TypeScript 7 (the native Go
// port this app is typechecked/built with) no longer ships that JS API, so the
// peer would resolve to a package the linter cannot load. Replace the peer with
// a private TypeScript 6.0 dependency for the linter packages only; nothing
// else in the app sees it.
const LINT_TS = "6.0.3";

function needsClassicTs(name) {
  return name === "typescript-eslint" || name.startsWith("@typescript-eslint/") || name === "ts-api-utils";
}

module.exports = {
  hooks: {
    readPackage(pkg) {
      if (needsClassicTs(pkg.name) && pkg.peerDependencies && pkg.peerDependencies.typescript) {
        delete pkg.peerDependencies.typescript;
        if (pkg.peerDependenciesMeta) delete pkg.peerDependenciesMeta.typescript;
        pkg.dependencies = { ...pkg.dependencies, typescript: LINT_TS };
      }
      return pkg;
    },
  },
};
