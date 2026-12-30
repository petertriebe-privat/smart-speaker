'use strict';
// Home Assistant's WebSocket API for both nodes, with n8n's own "Home Assistant API" credential.
// Node's built-in WebSocket: the package has no dependencies.

const AUTH_MS = 15000;

function address({ host, port, ssl }) {
	const name = String(host || '').trim().replace(/^(https?|wss?):\/\//, '').replace(/\/+$/, '');
	return `${ssl ? 'wss' : 'ws'}://${name}${port ? `:${port}` : ''}/api/websocket`;
}

// connect logs in and returns {call, onEvent, onClose, close}. call(message) sends a command and
// resolves with its result.
function connect(credentials, WebSocketClass = globalThis.WebSocket) {
	return new Promise((resolve, reject) => {
		const socket = new WebSocketClass(address(credentials));
		const waiting = new Map(); // command id -> {resolve, reject}
		let nextId = 1;
		let ready = false;
		let ended = false;
		const link = {
			onEvent: () => {},
			onClose: () => {},
			call: (message) =>
				new Promise((done, fail) => {
					if (ended) return fail(new Error('Home Assistant closed the connection'));
					const id = nextId++;
					waiting.set(id, { resolve: done, reject: fail });
					socket.send(JSON.stringify({ ...message, id }));
				}),
			close: () => {
				link.onClose = () => {};
				end(new Error('closed'));
			},
		};
		const timer = setTimeout(() => end(new Error('Home Assistant does not answer')), AUTH_MS);
		function end(error) {
			if (ended) return;
			ended = true;
			clearTimeout(timer);
			for (const { reject: fail } of waiting.values()) fail(error);
			waiting.clear();
			try {
				socket.close();
			} catch {}
			if (ready) link.onClose(error);
			else reject(error);
		}
		socket.addEventListener('error', () => end(new Error('Home Assistant is not reachable')));
		socket.addEventListener('close', () => end(new Error('Home Assistant closed the connection')));
		socket.addEventListener('message', ({ data }) => {
			let message;
			try {
				message = JSON.parse(data);
			} catch {
				return;
			}
			switch (message.type) {
				case 'auth_required':
					socket.send(JSON.stringify({ type: 'auth', access_token: credentials.accessToken }));
					break;
				case 'auth_ok':
					ready = true;
					clearTimeout(timer);
					resolve(link);
					break;
				case 'auth_invalid':
					end(new Error('Home Assistant refused the access token'));
					break;
				case 'result':
				case 'pong': {
					const command = waiting.get(message.id);
					waiting.delete(message.id);
					if (!command) break;
					if (message.success === false) {
						command.reject(new Error(`Home Assistant: ${message.error?.message || 'refused'}`));
					} else command.resolve(message.result);
					break;
				}
				case 'event':
					link.onEvent(message.event);
			}
		});
	});
}

// keep holds a subscription until close() is called: a dead link is noticed and connected again.
// first: the first connection's error is thrown (wrong token, wrong trigger) instead of retried.
async function keep(credentials, subscription, onEvent, options = {}) {
	const { WebSocketClass, retryMs = 10000, pingMs = 30000, log = () => {} } = options;
	let link;
	let stopped = false;
	let ping;
	let retry;
	const open = async () => {
		const fresh = await connect(credentials, WebSocketClass);
		if (stopped) return fresh.close();
		link = fresh;
		link.onEvent = onEvent;
		link.onClose = (error) => {
			clearInterval(ping);
			log(`${error.message}, connecting again`);
			again();
		};
		try {
			await link.call(subscription);
		} catch (error) {
			link.close();
			throw error;
		}
		let answered = true;
		ping = setInterval(() => {
			if (!answered) {
				const { onClose } = link;
				link.close();
				onClose(new Error('Home Assistant no longer answers'));
				return;
			}
			answered = false;
			link.call({ type: 'ping' }).then(() => (answered = true), () => {});
		}, pingMs);
	};
	const again = () => {
		if (stopped) return;
		retry = setTimeout(() => {
			open().catch((error) => {
				log(`${error.message}, trying again`);
				again();
			});
		}, retryMs);
	};
	await open();
	return () => {
		stopped = true;
		clearInterval(ping);
		clearTimeout(retry);
		link.close();
	};
}

module.exports = { address, connect, keep };
