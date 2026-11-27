#!/usr/bin/env python3
"""Read-only Telegram connection check. Never prints credentials or sends messages."""
import json
import pathlib
import re
import shlex
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

config = {}
env_path = pathlib.Path(__file__).resolve().parent.parent / '.env'
env_text = env_path.read_text(encoding='utf-8-sig')
for line in env_text.splitlines():
    line = line.strip()
    if not line or line.startswith('#'):
        continue
    key, sep, value = line.partition('=')
    if not sep:
        continue
    try:
        parts = shlex.split(value, comments=True)
    except ValueError:
        raise SystemExit('Invalid quoting in .env; values were not printed')
    config[key.strip()] = ' '.join(parts)

token = config.get('TELEGRAM_BOT_TOKEN', '')
chat = config.get('TELEGRAM_CHAT_ID', '')
print(json.dumps({'token_present': bool(token), 'chat_present': bool(chat), 'chat_format': 'username' if chat.startswith('@') else 'numeric' if chat.lstrip('-').isdigit() else 'invalid', 'rutracker_credentials_present': bool(config.get('RUTRACKER_LOGIN') and config.get('RUTRACKER_PASSWORD'))}))
print(json.dumps({'token_format_valid': bool(re.fullmatch(r'[0-9]+:[A-Za-z0-9_-]+',token)), 'token_has_bot_prefix': token.startswith('bot'), 'token_is_url': token.startswith(('http://','https://')), 'token_contains_whitespace': any(c.isspace() for c in token)}))
if not token:
    raise SystemExit(1)

def check(method, payload):
    request = urllib.request.Request('https://api.telegram.org/bot' + token + '/' + method, data=urllib.parse.urlencode(payload).encode())
    try:
        with urllib.request.urlopen(request, timeout=20) as response:
            data = json.load(response)
    except urllib.error.HTTPError as error:
        try:
            data = json.load(error)
        except Exception:
            data = {'ok': False, 'error_code': error.code}
    except Exception:
        print(json.dumps({'method': method, 'ok': False, 'reason': 'network_error'}))
        return None
    if not data.get('ok'):
        description = data.get('description', '')
        reason = next((text for text in ['chat not found', 'bot was blocked', 'bot is not a member', 'not enough rights', 'Unauthorized'] if text.lower() in description.lower()), 'request_rejected')
        print(json.dumps({'method': method, 'ok': False, 'error_code': data.get('error_code'), 'reason': reason}))
        return None
    print(json.dumps({'method': method, 'ok': True, **({'chat_type': data['result'].get('type')} if method == 'getChat' else {})}))
    return data['result']

bot = check('getMe', {})
if bot is None:
    raise SystemExit(1)
print(json.dumps({'bot_username': bot.get('username')}))
if '--discover-chat' in sys.argv:
    updates = check('getUpdates', {'timeout': 0, 'limit': 100})
    candidates = {}
    for update in updates or []:
        message = update.get('message', {})
        target = message.get('chat', {})
        if target.get('type') == 'private' and message.get('text', '').split('@')[0] == '/start' and message.get('date', 0) > time.time() - 1800:
            candidates[target['id']] = target.get('username', '')
    print(json.dumps({'recent_start_chats': [{'chat_id': key, 'username': value} for key, value in candidates.items()]}))
    if '--save-chat' not in sys.argv:
        raise SystemExit(0)
    if len(candidates) != 1:
        raise SystemExit('Expected exactly one recent /start chat; .env was not modified')
    chat = str(next(iter(candidates)))
    if env_path.read_text(encoding='utf-8-sig') != env_text:
        raise SystemExit('.env changed during verification; no overwrite performed')
    updated, count = re.subn(r'^TELEGRAM_CHAT_ID\s*=.*$', 'TELEGRAM_CHAT_ID="' + chat + '"', env_text, flags=re.M)
    if count > 1:
        raise SystemExit('Duplicate TELEGRAM_CHAT_ID definitions; .env was not modified')
    if count == 0:
        updated = env_text.rstrip() + '\nTELEGRAM_CHAT_ID="' + chat + '"\n'
    env_path.write_text(updated, encoding='utf-8')
    print(json.dumps({'chat_id_saved_to_env': True}))
if not chat:
    raise SystemExit('Telegram chat_id is not configured; send /start to the bot and discover it')
target = check('getChat', {'chat_id': chat})
if target is None:
    raise SystemExit(1)
member = check('getChatMember', {'chat_id': chat, 'user_id': bot['id']}) if target.get('type') != 'private' else None
if member is not None:
    print(json.dumps({'membership': member.get('status'), 'can_post_messages': member.get('can_post_messages')}))
