// uihost.js loads the real web UI script (static/app.js) under node, with a
// stand-in browser, and runs a test script inside the app's closure.
//
//   node uihost.js <app.js> <test.js>
//
// The page's DOM is a permissive stub: the app's startup code wires event
// handlers and fills elements, and every element it asks for exists. Startup
// fetches never settle and startup timers never fire, so only what the test
// calls runs. app.js hands its closure to window.__dibsTestScope; the test
// script is evaluated there (strict direct eval), so it can reassign the
// app's own helpers and state (e.g. `api = function () {...}`) before calling
// a real function. Declarations in the test script stay local to it.
'use strict';
const fs = require('fs');
const vm = require('vm');

const [appPath, testPath] = process.argv.slice(2);

// stub returns a stand-in DOM object: every property is another stub (stable
// per object), it can be called or constructed, it is never a thenable, it
// reads as '' or 0, and it iterates as empty.
function stub() {
  const own = {};
  return new Proxy(function () {}, {
    get(target, k) {
      if (Object.prototype.hasOwnProperty.call(own, k)) return own[k];
      if (k === 'then') return undefined;
      if (k === Symbol.toPrimitive) return () => '';
      if (k === Symbol.iterator) return function* () {};
      if (typeof k === 'symbol') return undefined;
      if (k === 'prototype') return target.prototype;
      if (k === 'length') return 0;
      own[k] = stub();
      return own[k];
    },
    set(_, k, v) { own[k] = v; return true; },
    apply() { return stub(); },
    construct() { return stub(); },
  });
}

const byId = new Map();
const document = stub();
document.getElementById = (id) => {
  if (!byId.has(id)) byId.set(id, stub());
  return byId.get(id);
};
document.createElement = () => stub();
document.hidden = false;
document.visibilityState = 'visible';

const store = new Map();
const localStorage = {
  getItem: (k) => (store.has(k) ? store.get(k) : null),
  setItem: (k, v) => { store.set(k, String(v)); },
  removeItem: (k) => { store.delete(k); },
};

const realTimers = {
  setTimeout, clearTimeout, setInterval, clearInterval,
};
const noop = () => 0;
const env = {
  window: globalThis,
  document,
  localStorage,
  sessionStorage: localStorage,
  navigator: stub(),
  location: stub(),
  history: stub(),
  matchMedia: () => ({ matches: false, addEventListener() {}, addListener() {} }),
  fetch: () => new Promise(() => {}),
  addEventListener() {},
  removeEventListener() {},
  IntersectionObserver: function () { return stub(); },
  ResizeObserver: function () { return stub(); },
  requestAnimationFrame: noop,
  cancelAnimationFrame: noop,
  requestIdleCallback: noop,
  setTimeout: noop,
  setInterval: noop,
  clearTimeout: noop,
  clearInterval: noop,
  open: noop,
};
for (const [k, v] of Object.entries(env)) {
  Object.defineProperty(globalThis, k, { value: v, writable: true, configurable: true });
}

let scope = null;
globalThis.__dibsTestScope = (evaluate) => { scope = evaluate; };
vm.runInThisContext(fs.readFileSync(appPath, 'utf8'), { filename: appPath });
if (!scope) throw new Error(appPath + ' did not hand its scope to __dibsTestScope');

// Startup is done: from here on timers are real, so the test can wait.
Object.assign(globalThis, realTimers);
scope(fs.readFileSync(testPath, 'utf8'));
