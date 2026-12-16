"""The keys a server in the internet needs, out of the household's local/secrets.json.

Usage: server_secrets.py <secrets.json> <out.json> [<home gateway's host:port>]

A list of what goes, not of what stays: the landline, the Wi-Fi, OpenAI's administration key and
whatever is added later stay at home. Never prints values.
"""
import json
import sys

KEYS = {
    'ASSISTANT_NAME', 'OPENAI_API_KEY', 'PEER_KEY', 'OWNER_NAME', 'OWNER_EMAIL',
    # the house, over the home gateway only (their addresses are replaced by the tunnel's)
    'HA_TOKEN', 'HA_URL', 'MQTT_PASSWORD', 'MQTT_URL', 'MQTT_USER',
    'GOOGLE_AGENT_CLIENT_ID', 'GOOGLE_AGENT_CLIENT_SECRET', 'GOOGLE_AGENT_REFRESH_TOKEN', 'GOOGLE_CLIENT_ID',
    'GOOGLE_CLIENT_SECRET', 'GOOGLE_REFRESH_TOKEN', 'GOOGLE_MAPS_API_KEY',
    # the primary's login, which this one takes over, may be the web client's
    'GOOGLE_WEB_CLIENT_ID', 'GOOGLE_WEB_CLIENT_SECRET', 'GOOGLE_AGENT_WEB_CLIENT_ID', 'GOOGLE_AGENT_WEB_CLIENT_SECRET',
    'MAIL_ADDRESS', 'MAIL_AUTHSERV_ID', 'MAIL_IMAP_HOST', 'MAIL_PASSWORD', 'MAIL_SENT_FOLDER', 'MAIL_SMTP_HOST',
    'WATCHED_MAILBOXES', 'PRINTER_EMAIL', 'DHL_API_KEY', 'GEMINI_API_KEY', 'TAVILY_API_KEY',
    'SPOTIFY_CLIENT_ID', 'SPOTIFY_CLIENT_SECRET', 'SPOTIFY_REFRESH_TOKEN', 'SPOTIFY_ACCOUNTS', 'SPOTIFY_ROOM_SPEAKERS',
    'TELEGRAM_BOT_TOKEN', 'TELEGRAM_OWNER_ID', 'WHATSAPP_ACCESS_TOKEN', 'WHATSAPP_PHONE_NUMBER_ID',
}


def select(secrets, endpoints=''):
    """The server's part of secrets; without a way home nothing of the house."""
    out = {k: v for k, v in secrets.items() if k in KEYS}
    if endpoints:
        out['HOME_ENDPOINTS'] = endpoints
    else:
        for k in ('HA_TOKEN', 'HA_URL', 'MQTT_PASSWORD', 'MQTT_URL', 'MQTT_USER', 'PEER_KEY'):
            out.pop(k, None)
    return out


def main():
    with open(sys.argv[1], encoding='utf-8') as f:
        secrets = json.load(f)
    out = select(secrets, sys.argv[3] if len(sys.argv) > 3 else '')
    with open(sys.argv[2], 'w', encoding='utf-8', newline='\n') as f:
        json.dump(out, f, ensure_ascii=False)
    print('%d keys go to the server; these stay at home: %s' % (len(out), ', '.join(sorted(set(secrets) - set(out)))))


if __name__ == '__main__':
    main()
