'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const { address, keep } = require('./nodes/ha.js');
const { Assistant, ask, fire, material } = require('./nodes/Assistant.node.js');
const { HomeAssistantTrigger, trigger } = require('./nodes/HomeAssistantTrigger.node.js');

// A Home Assistant that answers in the same process. onCommand gets each command after the login.
function fakeHA(onCommand, { token = 'good' } = {}) {
	const sockets = [];
	class FakeSocket extends EventTarget {
		constructor(url) {
			super();
			this.url = url;
			sockets.push(this);
			setTimeout(() => this.say({ type: 'auth_required' }));
		}
		say(message) {
			this.dispatchEvent(new MessageEvent('message', { data: JSON.stringify(message) }));
		}
		send(text) {
			const message = JSON.parse(text);
			setTimeout(() => {
				if (message.type === 'auth') this.say({ type: message.access_token === token ? 'auth_ok' : 'auth_invalid' });
				else if (message.type === 'ping') this.say({ id: message.id, type: 'pong' });
				else {
					const error = onCommand(message, this);
					this.say({ id: message.id, type: 'result', success: !error, error: error && { message: error }, result: null });
				}
			});
		}
		close() {
			this.closed = true;
		}
	}
	return { FakeSocket, sockets };
}
const credentials = { host: 'ha.example.com', port: 443, ssl: true, accessToken: 'good' };

test('address', () => {
	assert.equal(address(credentials), 'wss://ha.example.com:443/api/websocket');
	assert.equal(address({ host: 'http://ha.local/', port: 8123 }), 'ws://ha.local:8123/api/websocket');
});

test('ask waits for its own answer', async () => {
	const seen = [];
	const { FakeSocket, sockets } = fakeHA((message, socket) => {
		seen.push(message);
		if (message.type !== 'fire_event') return;
		const event = (id, text) => socket.say({ type: 'event', event: { data: { id, ok: true, text } } });
		setTimeout(() => {
			event('of another flow', 'wrong');
			event(message.event_data.id, '42 Euro');
		});
	});
	const result = await ask(credentials, 'jarvis', { instruction: 'Betrag?', data: { a: 1 } }, 1000, FakeSocket);
	assert.equal(result.text, '42 Euro');
	assert.deepEqual(seen.map((m) => [m.type, m.event_type]), [
		['subscribe_events', 'jarvis_task_result'],
		['fire_event', 'jarvis_task'],
	]);
	assert.deepEqual(seen[1].event_data.data, { a: 1 });
	assert.ok(sockets[0].closed);
});

test('ask fails clearly', async () => {
	const silent = fakeHA(() => {});
	await assert.rejects(ask(credentials, 'jarvis', {}, 20, silent.FakeSocket), /did not answer within/);
	assert.ok(silent.sockets[0].closed);
	await assert.rejects(ask({ ...credentials, accessToken: 'bad' }, 'jarvis', {}, 1000, silent.FakeSocket), /refused the access token/);
	const user = fakeHA(() => 'Unauthorized');
	await assert.rejects(ask(credentials, 'jarvis', {}, 1000, user.FakeSocket), /Unauthorized/);
	await assert.rejects(fire(credentials, 'jarvis_announce', {}, user.FakeSocket), /Unauthorized/);
});

test('keep connects again and stops', async () => {
	const { FakeSocket, sockets } = fakeHA(() => {});
	const events = [];
	const stop = await keep(credentials, { type: 'subscribe_trigger' }, (e) => events.push(e), { WebSocketClass: FakeSocket, retryMs: 5 });
	sockets[0].say({ type: 'event', event: 1 });
	sockets[0].dispatchEvent(new Event('close'));
	await new Promise((done) => setTimeout(done, 60));
	assert.equal(sockets.length, 2);
	sockets[1].say({ type: 'event', event: 2 });
	assert.deepEqual(events, [1, 2]);
	stop();
	await new Promise((done) => setTimeout(done, 30));
	assert.equal(sockets.length, 2);
	assert.ok(sockets[1].closed);
});

test('keep tells a wrong trigger at once', async () => {
	const { FakeSocket, sockets } = fakeHA(() => 'invalid trigger');
	await assert.rejects(keep(credentials, {}, () => {}, { WebSocketClass: FakeSocket, retryMs: 5 }), /invalid trigger/);
	await new Promise((done) => setTimeout(done, 30));
	assert.equal(sockets.length, 1);
});

test('triggers', () => {
	assert.deepEqual(trigger({ on: 'state', entities: 'a.b, c.d', to: 'on' }), { platform: 'state', entity_id: ['a.b', 'c.d'], to: 'on' });
	assert.equal(trigger({ on: 'state', entities: 'a.b' }).to, null);
	assert.deepEqual(trigger({ on: 'event', eventType: 'x', eventData: '{"k":1}' }), { platform: 'event', event_type: 'x', event_data: { k: 1 } });
	assert.deepEqual(trigger({ on: 'event', eventType: 'x', eventData: '' }), { platform: 'event', event_type: 'x' });
	assert.deepEqual(trigger({ on: 'custom', custom: '{"platform":"sun"}' }), { platform: 'sun' });
	assert.throws(() => trigger({ on: 'state', entities: ' ' }), /entity is missing/);
});

test('material', () => {
	assert.equal(material(' '), undefined);
	assert.deepEqual(material('{"a":1}'), { a: 1 });
	assert.equal(material('Rechnung 12'), 'Rechnung 12');
	assert.deepEqual(material([1]), [1]);
});

test('descriptions', () => {
	for (const node of [new Assistant(), new HomeAssistantTrigger()]) {
		assert.deepEqual(node.description.credentials, [{ name: 'homeAssistantApi', required: true }]);
	}
});
