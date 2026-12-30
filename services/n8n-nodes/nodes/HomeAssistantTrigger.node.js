'use strict';
const { keep } = require('./ha.js');

const list = (value) => String(value || '').split(',').map((part) => part.trim()).filter(Boolean);
const object = (value) => (typeof value === 'string' ? JSON.parse(value.trim() || '{}') : value);

// trigger: Home Assistant's own trigger, so it filters before anything is sent.
function trigger({ on, entities, from, to, eventType, eventData, custom }) {
	if (on === 'state') {
		const ids = list(entities);
		if (ids.length === 0) throw new Error('An entity is missing');
		const t = { platform: 'state', entity_id: ids };
		if (from) t.from = from;
		// without "to" every change of an attribute would start the flow, too
		t.to = to || null;
		return t;
	}
	if (on === 'event') {
		if (!eventType) throw new Error('The event type is missing');
		const t = { platform: 'event', event_type: eventType };
		const data = object(eventData);
		if (Object.keys(data).length > 0) t.event_data = data;
		return t;
	}
	return object(custom);
}

const only = (...on) => ({ show: { on } });

class HomeAssistantTrigger {
	constructor() {
		this.description = {
			displayName: 'Home Assistant Trigger',
			name: 'homeAssistantTrigger',
			icon: 'fa:home',
			group: ['trigger'],
			version: 1,
			subtitle: '={{$parameter["on"] === "event" ? $parameter["eventType"] : $parameter["on"]}}',
			description: 'Starts the workflow when a device in Home Assistant changes its state, on an event, or on any other Home Assistant trigger',
			defaults: { name: 'Home Assistant Trigger' },
			inputs: [],
			outputs: ['main'],
			credentials: [{ name: 'homeAssistantApi', required: true }],
			properties: [
				{
					displayName: 'Trigger On',
					name: 'on',
					type: 'options',
					noDataExpression: true,
					default: 'state',
					options: [
						{ name: 'State Change', value: 'state', description: 'An entity changes its state' },
						{ name: 'Event', value: 'event', description: 'An event is fired' },
						{ name: 'Custom', value: 'custom', description: 'Any Home Assistant trigger as JSON' },
					],
				},
				{
					displayName: 'Entities',
					name: 'entities',
					type: 'string',
					required: true,
					default: '',
					placeholder: 'binary_sensor.front_door, sensor.washer',
					description: 'Entity IDs, separated by commas',
					displayOptions: only('state'),
				},
				{ displayName: 'From', name: 'from', type: 'string', default: '', description: 'Only from this state; empty for any', displayOptions: only('state') },
				{ displayName: 'To', name: 'to', type: 'string', default: '', description: 'Only to this state; empty for any', displayOptions: only('state') },
				{ displayName: 'Event Type', name: 'eventType', type: 'string', required: true, default: '', placeholder: 'mobile_app_notification_action', displayOptions: only('event') },
				{ displayName: 'Event Data', name: 'eventData', type: 'json', default: '{}', description: 'Only events with these values', displayOptions: only('event') },
				{
					displayName: 'Trigger',
					name: 'custom',
					type: 'json',
					default: '{\n  "platform": "sun",\n  "event": "sunset"\n}',
					description: 'A trigger as in an automation, as JSON',
					displayOptions: only('custom'),
				},
			],
		};
	}

	async trigger() {
		const { NodeOperationError } = require('n8n-workflow');
		const credentials = await this.getCredentials('homeAssistantApi');
		const wanted = {};
		for (const name of ['on', 'entities', 'from', 'to', 'eventType', 'eventData', 'custom']) {
			wanted[name] = this.getNodeParameter(name, '');
		}
		const start = async () => {
			try {
				return await keep(
					credentials,
					{ type: 'subscribe_trigger', trigger: trigger(wanted) },
					(event) => this.emit([this.helpers.returnJsonArray([event.variables?.trigger ?? event])]),
					{ log: (text) => this.logger.warn(`Home Assistant Trigger: ${text}`) },
				);
			} catch (error) {
				throw new NodeOperationError(this.getNode(), error);
			}
		};
		if (this.getMode() !== 'manual') return { closeFunction: await start() };
		let stop = () => {};
		return {
			manualTriggerFunction: async () => {
				stop = await start();
			},
			closeFunction: async () => stop(),
		};
	}
}

module.exports = { HomeAssistantTrigger, trigger };
