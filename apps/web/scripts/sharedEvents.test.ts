import test, { afterEach } from "node:test";
import assert from "node:assert/strict";
import { sharedEvents, streamKey, type Channel, type Locks, type Source, type Tabs } from "../src/lib/sharedEvents.ts";

const settle = (ms = 5) => new Promise((r) => setTimeout(r, ms));

// a tab left open by a failed assertion would keep the process running
const opened: { close(): void }[] = [];
afterEach(() => opened.splice(0).forEach((t) => t.close()));

/** Web Locks for one exclusive name each, with abort and steal. */
class FakeLocks implements Locks {
  held = new Map<string, { fail: (e: Error) => void }>();
  waiting: { name: string; run: () => void }[] = [];
  request(name: string, options: { signal?: AbortSignal; steal?: boolean }, hold: () => Promise<void>) {
    return new Promise<void>((done, fail) => {
      const run = () => {
        const mine = { fail };
        this.held.set(name, mine);
        // granted at once, told a moment later, like the browser
        void Promise.resolve().then(hold).then(() => {
          if (this.held.get(name) !== mine) return;
          this.held.delete(name);
          const i = this.waiting.findIndex((w) => w.name === name);
          if (i >= 0) this.waiting.splice(i, 1)[0].run();
          done();
        });
      };
      if (options.steal) {
        this.held.get(name)?.fail(new Error("stolen"));
        run();
      } else if (!this.held.has(name)) run();
      else {
        const w = { name, run };
        this.waiting.push(w);
        options.signal?.addEventListener("abort", () => {
          this.waiting = this.waiting.filter((x) => x !== w);
          fail(new Error("aborted"));
        });
      }
    });
  }
}

class FakeSource implements Source {
  readyState = 0;
  onerror: ((e: Event) => void) | null = null;
  on = new Map<string, (m: MessageEvent) => void>();
  addEventListener(type: string, fn: (m: MessageEvent) => void) {
    this.on.set(type, fn);
  }
  close() {
    this.readyState = 2;
  }
  say(type: string, data = "{}") {
    if (type === "hello") this.readyState = 1;
    this.on.get(type)?.({ data } as MessageEvent);
  }
  fail(state: number) {
    this.readyState = state;
    this.onerror?.({} as Event);
  }
}

function world() {
  const locks = new FakeLocks();
  const channels: (Channel & { name: string; asleep?: boolean })[] = [];
  const sources: FakeSource[] = [];
  const channel = (name: string) => {
    const c: (typeof channels)[number] = {
      name,
      onmessage: null,
      postMessage: (data) => {
        for (const o of [...channels]) if (o !== c && o.name === name) queueMicrotask(() => !o.asleep && o.onmessage?.({ data: structuredClone(data) } as MessageEvent));
      },
      close: () => void channels.splice(channels.indexOf(c), 1),
    };
    channels.push(c);
    return c;
  };
  const tab = (key = "k", over: Partial<Tabs> = {}) => {
    const t = { got: [] as string[], down: [] as boolean[], hidden: false, show: () => {}, close: () => {}, channel: undefined as undefined | (typeof channels)[number] };
    const tabs: Tabs = { locks, channel, hidden: () => t.hidden, onShow: (fn) => ((t.show = fn), () => {}), ...over };
    const stream = sharedEvents(
      { key, types: ["hello", "x"], open: () => (sources.push(new FakeSource()), sources.at(-1)!), on: (type, data) => t.got.push(type + data), onDown: (gaveUp) => t.down.push(gaveUp) },
      tabs,
      { check: 1e6, answer: 10 },
    );
    opened.push(stream);
    t.close = () => stream.close();
    t.channel = channels.at(-1);
    return t;
  };
  return { tab, sources, live: () => sources.filter((s) => s.readyState !== 2) };
}

test("many tabs share one stream and all see its events", async () => {
  const w = world();
  const tabs = [w.tab(), w.tab(), w.tab()];
  await settle();
  assert.equal(w.sources.length, 1);
  w.sources[0].say("hello");
  w.sources[0].say("x", "1");
  await settle();
  for (const t of tabs) assert.deepEqual(t.got, ["hello{}", "x1"]);
  // a tab opened later is greeted, the others are not greeted again
  const late = w.tab();
  await settle();
  assert.deepEqual(late.got, ["hello{}"]);
  assert.deepEqual(tabs[1].got, ["hello{}", "x1"]);
  assert.equal(w.sources.length, 1);
  tabs.forEach((t) => t.close());
  late.close();
  assert.equal(w.live().length, 0);
});

test("the next tab takes over when the leading one closes", async () => {
  const w = world();
  const [a, b, c] = [w.tab(), w.tab(), w.tab()];
  await settle();
  w.sources[0].say("hello");
  await settle();
  a.close();
  await settle();
  assert.equal(w.sources.length, 2);
  assert.equal(w.live().length, 1);
  w.sources[1].say("hello");
  w.sources[1].say("x", "2");
  await settle();
  for (const t of [b, c]) assert.deepEqual(t.got, ["hello{}", "hello{}", "x2"]);
  assert.deepEqual(a.got, ["hello{}"]);
  b.close();
  c.close();
});

test("only the leading tab reopens a stream the browser gave up", async () => {
  const w = world();
  const [a, b] = [w.tab(), w.tab()];
  await settle();
  w.sources[0].say("hello");
  w.sources[0].fail(0);
  w.sources[0].fail(2);
  await settle();
  assert.deepEqual(a.down, [false, true]);
  assert.deepEqual(b.down, [false, false]);
  // the leading tab is in front and retries: it keeps the lead
  await settle(30);
  assert.equal(w.sources.length, 1);
  a.close();
  b.close();
});

test("a tab in front takes the lead from one that was put to sleep", async () => {
  const w = world();
  const [a, b] = [w.tab(), w.tab()];
  await settle();
  w.sources[0].say("hello");
  await settle();
  b.show();
  await settle(30);
  assert.equal(w.sources.length, 1, "an awake leader stays");
  a.hidden = true;
  a.channel!.asleep = true;
  b.show();
  await settle(30);
  assert.equal(w.sources.length, 2);
  assert.equal(w.live().length, 1, "the old stream is closed");
  a.channel!.asleep = false;
  w.sources[1].say("hello");
  w.sources[1].say("x", "3");
  await settle();
  assert.equal(a.got.at(-1), "x3");
  assert.equal(b.got.at(-1), "x3");
  // and the one that slept is next in line again
  b.close();
  await settle();
  assert.equal(w.sources.length, 3);
  assert.equal(w.live().length, 1);
  a.close();
  assert.equal(w.live().length, 0);
});

test("a broken stream in a hidden tab moves to the tab in front", async () => {
  const w = world();
  const [a, b] = [w.tab(), w.tab()];
  await settle();
  w.sources[0].say("hello");
  a.hidden = true;
  w.sources[0].fail(2);
  await settle(30);
  assert.equal(w.sources.length, 2);
  a.close();
  b.close();
});

test("tabs of different people do not share, and without locks each opens its own", async () => {
  const w = world();
  const tabs = [w.tab("k1"), w.tab("k2"), w.tab("k1", { locks: undefined }), w.tab("k1", { channel: undefined })];
  await settle();
  assert.equal(w.sources.length, 4);
  tabs.forEach((t) => t.close());
  assert.equal(w.live().length, 0);
  assert.notEqual(streamKey("token-a"), streamKey("token-b"));
  assert.ok(!streamKey("token-a").includes("token"));
});
