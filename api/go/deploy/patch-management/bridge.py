"""Update only the published manual patch action; all other compiled code stays intact."""
import re

def patch_manual_action(source):
    pattern = re.compile(r'async function (?P<function>[\w$]+)\((?P<agent>[\w$]+)\)\{const\{data:(?P<result>[\w$]+)\}=await [\w$]+\.post\(`\$\{(?P<base>[\w$]+)\}/\$\{(?P=agent)\}/install/`\);return (?P=result)\}')
    matches = [match for match in pattern.finditer(source) if re.search(r'const '+re.escape(match['base'])+r'="/winupdate";',source)]
    if len(matches) != 1:
        raise ValueError('Expected exactly one existing manual patch installation action')
    match = matches[0]
    for label in ['Install Approved Updates', 'Install Patches Now']:
        if source.count(label) != 1:
            raise ValueError('Unexpected patch action labels')
    replacement = 'async function '+match['function']+'('+match['agent']+'){window.location.assign("/patch-management/"+encodeURIComponent('+match['agent']+'));return"Transaktionsvorschau geöffnet"}'
    updated = source[:match.start()]+replacement+source[match.end():]
    return updated.replace('Install Approved Updates','Transaktionsvorschau öffnen').replace('Install Patches Now','Transaktion vorbereiten')
