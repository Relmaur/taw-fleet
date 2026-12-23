// Herdr's API as the refresh tests need it: G.exec answers taw-fleet, and
// G.watch[folder] fires that folder's pending watch.
const G = globalThis.G;
const none = () => {};
export const exec = (_exe, args) => G.exec(args);
export const watchFolder = (dir) => {
  if (G.noFolder?.(dir)) return Promise.reject(new Error("no such folder"));
  const p = new Promise((done) => { G.watch[dir] = done; });
  return Object.assign(p, { cancel: none });
};
export const home = () => "/home", appHome = () => "/app", readTextFile = async () => null;
export const checking = () => false, props = () => null, window = () => ({ visible: true });
export const nextCommand = () => new Promise(none), shared = () => null, setShared = none;
export const terminals = () => [], spaces = () => [], panes = () => [], focused = () => null;
export const settings = () => ({}), hc = async () => ({}), run = none, notify = none, openOverlay = none;
export const theme = () => new Proxy({}, { get: (_t, k) => String(k) });
