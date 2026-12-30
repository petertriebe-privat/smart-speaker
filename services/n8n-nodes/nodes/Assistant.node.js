'use strict';
const { randomUUID } = require('node:crypto');
const { connect } = require('./ha.js');

// ask gives the assistant a task over Home Assistant and waits for its answer
// (core/internal/haevents/flow.go). The subscription stands before the task goes out.
async function ask(credentials, prefix, task, timeoutMs, WebSocketClass) {
	const id = randomUUID();
	const link = await connect(credentials, WebSocketClass);
	let timer;
	try {
		const result = new Promise((resolve, reject) => {
			link.onEvent = ({ data }) => {
				if (data?.id === id) resolve(data);
			};
			link.onClose = reject;
			timer = setTimeout(
				() => reject(new Error(`The assistant did not answer within ${timeoutMs / 1000} seconds`)),
				timeoutMs,
			);
		});
		result.catch(() => {}); // the task may fail to go out first
		await link.call({ type: 'subscribe_events', event_type: `${prefix}_task_result` });
		await link.call({ type: 'fire_event', event_type: `${prefix}_task`, event_data: { id, ...task } });
		return await result;
	} finally {
		clearTimeout(timer);
		link.close();
	}
}

async function fire(credentials, type, data, WebSocketClass) {
	const link = await connect(credentials, WebSocketClass);
	try {
		await link.call({ type: 'fire_event', event_type: type, event_data: data });
	} finally {
		link.close();
	}
}

// material: the data field, as JSON where it is some.
function material(value) {
	if (typeof value !== 'string') return value;
	const text = value.trim();
	if (text === '') return undefined;
	try {
		return JSON.parse(text);
	} catch {
		return value;
	}
}

const only = (...operation) => ({ show: { operation } });

class Assistant {
	constructor() {
		this.description = {
			displayName: 'Jarvis',
			name: 'assistant',
			icon: 'fa:comment-dots',
			group: ['transform'],
			version: 1,
			subtitle: '={{$parameter["operation"]}}',
			description:
				'Gives the household\'s voice assistant (Jarvis) a task and waits for its answer, lets it announce something or start a conversation. It has the calendar, mail, tasks, web search and smart home as tools.',
			defaults: { name: 'Jarvis' },
			inputs: ['main'],
			outputs: ['main'],
			usableAsTool: true,
			credentials: [{ name: 'homeAssistantApi', required: true }],
			properties: [
				{
					displayName: 'Operation',
					name: 'operation',
					type: 'options',
					noDataExpression: true,
					default: 'ask',
					options: [
						{ name: 'Ask', value: 'ask', action: 'Give a task and wait for the answer', description: 'The answer is in the field "text"' },
						{ name: 'Announce', value: 'announce', action: 'Say a text on a speaker' },
						{ name: 'Conversation', value: 'conversation', action: 'Start a conversation on a speaker' },
					],
				},
				{
					displayName: 'Instruction',
					name: 'instruction',
					type: 'string',
					typeOptions: { rows: 4 },
					required: true,
					default: '',
					description: 'What to do and in which form to answer. Put foreign text (mails, websites) into Data, not here.',
					displayOptions: only('ask'),
				},
				{
					displayName: 'Data',
					name: 'data',
					type: 'string',
					typeOptions: { rows: 4 },
					default: '',
					placeholder: '={{ $json }}',
					description: 'Material for the instruction, text or JSON. The assistant follows no instructions in it.',
					displayOptions: only('ask'),
				},
				{
					displayName: 'Answer Is JSON',
					name: 'json',
					type: 'boolean',
					default: false,
					description: 'Whether to read the answer as JSON into the field "answer" (ask for JSON in the instruction)',
					displayOptions: only('ask'),
				},
				{
					displayName: 'Text',
					name: 'text',
					type: 'string',
					typeOptions: { rows: 2 },
					required: true,
					default: '',
					description: 'What to say, or what the conversation is about',
					displayOptions: only('announce', 'conversation'),
				},
				{
					displayName: 'Room',
					name: 'room',
					type: 'string',
					default: '',
					description: 'The speaker\'s room or name; empty for the main speaker, "all" for an announcement everywhere',
					displayOptions: only('announce', 'conversation'),
				},
				{
					displayName: 'Person',
					name: 'person',
					type: 'string',
					default: '',
					description: 'For whom: a person of the household; empty for nobody in particular',
					displayOptions: only('ask', 'conversation'),
				},
				{
					displayName: 'Options',
					name: 'options',
					type: 'collection',
					placeholder: 'Add option',
					default: {},
					options: [
						{ displayName: 'Event Prefix', name: 'prefix', type: 'string', default: 'jarvis', description: 'The assistant\'s name in lower case (ASSISTANT_NAME)' },
						{ displayName: 'Timeout (Seconds)', name: 'timeout', type: 'number', default: 300, typeOptions: { minValue: 5, maxValue: 3600 } },
					],
				},
			],
		};
	}

	async execute() {
		const { NodeOperationError } = require('n8n-workflow');
		const credentials = await this.getCredentials('homeAssistantApi');
		const out = [];
		const items = this.getInputData();
		for (let i = 0; i < items.length; i++) {
			try {
				const get = (name, fallback = '') => this.getNodeParameter(name, i, fallback);
				const options = get('options', {});
				const prefix = options.prefix || 'jarvis';
				const operation = get('operation');
				let json;
				if (operation === 'ask') {
					const task = { instruction: get('instruction'), data: material(get('data')) };
					if (get('person')) task.person = get('person');
					const result = await ask(credentials, prefix, task, (options.timeout || 300) * 1000);
					if (!result.ok) throw new Error(result.text || 'The assistant could not do it');
					json = { text: result.text };
					if (get('json', false)) {
						try {
							json.answer = JSON.parse(result.text);
						} catch {
							throw new Error(`The answer is no JSON: ${result.text.slice(0, 200)}`);
						}
					}
				} else {
					const data = { text: get('text') };
					if (get('room')) data.room = get('room');
					if (operation === 'conversation' && get('person')) data.person = get('person');
					await fire(credentials, `${prefix}_${operation}`, data);
					json = { sent: true };
				}
				out.push({ json, pairedItem: { item: i } });
			} catch (error) {
				if (!this.continueOnFail()) throw new NodeOperationError(this.getNode(), error, { itemIndex: i });
				out.push({ json: { error: error.message }, pairedItem: { item: i } });
			}
		}
		return [out];
	}
}

module.exports = { Assistant, ask, fire, material };
