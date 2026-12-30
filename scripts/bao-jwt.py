"""Convert the cluster's public RSA signing keys to OpenBao JWT configuration."""
import base64
import json
import sys
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa


def integer(value):
    return int.from_bytes(base64.urlsafe_b64decode(value + '==='), 'big')


keys = []
for key in json.load(sys.stdin)['keys']:
    if key['kty'] == 'RSA' and key.get('use', 'sig') == 'sig':
        public = rsa.RSAPublicNumbers(integer(key['e']), integer(key['n'])).public_key()
        keys.append(public.public_bytes(serialization.Encoding.PEM,
                                        serialization.PublicFormat.SubjectPublicKeyInfo).decode())
if not keys:
    sys.exit('Expected an RSA service account issuer')
print(json.dumps(dict(bound_issuer=sys.argv[1], jwt_validation_pubkeys=keys,
                      jwt_supported_algs=['RS256'])))
