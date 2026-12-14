// gdslim verify runs this in the page before any of the game's scripts. The
// game's clock moves only when gdslim lets a frame run, so a scenario plays
// out the same at any machine load, and the same in every build:
//
// - requestAnimationFrame callbacks are held until gdslim grants frames
//   (window.__gdslim.advance). Each granted frame runs the callbacks queued
//   before it, as a browser frame does.
// - performance.now() stands still between frames and moves 1/60 s at each
//   one, so Godot sees the same delta every frame. Date.now() follows it from
//   a fixed date, so a game that seeds its random numbers from the time gets
//   the same seed on every load.
// - A loop that waits for the clock to move (a busy wait) would never end:
//   after spinLimit reads within one frame, each read moves the clock 1 ms.
// - Whatever reaches an AudioContext's speakers is also fed to an analyser,
//   so gdslim can tell whether the game plays sound.
(() => {
	'use strict';
	if (window.__gdslim) {
		return;
	}
	const frameMs = 1000 / 60;
	const spinLimit = 100000;
	const epoch = Date.UTC(2026, 0, 1);
	const realRAF = window.requestAnimationFrame.bind(window);
	const realSetTimeout = window.setTimeout.bind(window);
	const realSetInterval = window.setInterval.bind(window);

	let now = 1000; // ms, what performance.now() returns
	let reads = 0; // performance.now() calls since the last frame
	let maxReads = 0;
	let frames = 0; // frames run
	let granted = 0; // frames gdslim allows
	let queue = new Map();
	let nextID = 1;
	let scheduled = false;
	let waiters = [];

	function frame() {
		scheduled = false;
		now += frameMs;
		maxReads = Math.max(maxReads, reads);
		reads = 0;
		frames++;
		const callbacks = queue;
		queue = new Map();
		for (const cb of callbacks.values()) {
			try {
				cb(now);
			} catch (e) {
				reportError(e);
			}
		}
		// A game that asks for no next frame has stopped: its waiters
		// hear so now rather than at their timeout.
		const stopped = queue.size === 0;
		waiters = waiters.filter((w) => {
			if (frames < w.until && !stopped) {
				return true;
			}
			w.finish();
			return false;
		});
		schedule();
	}

	function schedule() {
		if (!scheduled && frames < granted && queue.size > 0) {
			scheduled = true;
			realRAF(frame);
		}
	}

	window.requestAnimationFrame = function requestAnimationFrame(cb) {
		const id = nextID++;
		queue.set(id, cb);
		schedule();
		return id;
	};
	window.cancelAnimationFrame = function cancelAnimationFrame(id) {
		queue.delete(id);
	};
	performance.now = function now_() {
		if (++reads > spinLimit) {
			now += 1;
		}
		return now;
	};
	Date.now = function dateNow() {
		return epoch + Math.floor(now);
	};

	// Sound: tap every connection to a context's destination.
	const analysers = [];
	const contexts = [];
	let peak = 0; // the loudest sample since the last check
	const realConnect = AudioNode.prototype.connect;
	AudioNode.prototype.connect = function connect(dest, ...rest) {
		const r = realConnect.call(this, dest, ...rest);
		if (dest instanceof AudioDestinationNode) {
			const ctx = dest.context;
			let a = analysers.find((x) => x.context === ctx);
			if (!a) {
				a = ctx.createAnalyser();
				a.fftSize = 2048;
				analysers.push(a);
				contexts.push(ctx);
			}
			try {
				realConnect.call(this, a, rest[0] || 0);
			} catch {
				// An output index the analyser has no input for.
			}
		}
		return r;
	};
	const samples = new Float32Array(2048);
	realSetInterval(() => {
		for (const a of analysers) {
			a.getFloatTimeDomainData(samples);
			for (const s of samples) {
				peak = Math.max(peak, Math.abs(s));
			}
		}
	}, 20);

	window.__gdslim = {
		frameMs,
		// advance lets n more frames run and resolves once they have, once
		// the game stops asking for frames, or after timeoutMs of real time,
		// with how many ran. The game stays paused after.
		advance(n, timeoutMs) {
			const start = frames;
			const until = frames + n;
			const answer = () => {
				granted = frames;
				return { ran: frames - start, done: frames >= until, waiting: queue.size };
			};
			if (queue.size === 0) {
				return Promise.resolve(answer());
			}
			granted = until;
			return new Promise((resolve) => {
				let timer = 0;
				const w = {
					until,
					finish: () => {
						clearTimeout(timer);
						resolve(answer());
					},
				};
				waiters.push(w);
				timer = realSetTimeout(() => {
					waiters = waiters.filter((x) => x !== w);
					resolve(answer());
				}, timeoutMs);
				schedule();
			});
		},
		// sound returns the loudest sample since the last call, and resets it.
		sound() {
			const p = peak;
			peak = 0;
			return { peak: p, contexts: contexts.map((c) => c.state) };
		},
		stats() {
			return { frames, granted, now, maxReads, waiting: queue.size };
		},
	};
})();
