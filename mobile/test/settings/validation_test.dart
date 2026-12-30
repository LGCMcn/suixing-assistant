import 'package:flutter_test/flutter_test.dart';

import '../../lib/screens/settings/validation.dart';

void main() {
  test('base URL matches accepted paths and rejects credential and action suffixes', () {
    expect(baseUrl(' https://example.invalid/api/v1/// '), 'https://example.invalid/api/v1');
    for (final url in [
      'http://example.invalid',
      'https:///empty',
      'https://@example.invalid',
      'https://user@example.invalid',
      'https://example.invalid/path?',
      'https://example.invalid/#fragment',
      'https://example.invalid/a/../b',
      'https://example.invalid/a/%2e%2e/b',
      'https://example.invalid/v1/chat/completions',
      'https://example.invalid/v1/messages',
      'https://example.invalid/v1/responses',
      'https://example.invalid/v1/models/',
      'https://example.invalid/v1/%6dodels',
      'https://example.invalid/v1/a b',
      'https://example.invalid/${'长' * 164}',
    ]) {
      expect(_error(url: url), isNotNull, reason: url);
    }
    expect(_error(url: 'https://example.invalid:8443/compatible-mode/v1/'), isNull);
    expect(_error(url: 'https://example.invalid/版本'), isNull);
  });

  test('model identifiers are ordered, unique and bounded', () {
    expect(modelIds('a,b， a\r\n c\n\nb'), ['a', 'b', 'c']);
    expect(_error(models: []), isNull);
    expect(_error(models: ['a_1./:+@-B', 'a' * 160]), isNull);
    for (final invalid in ['_model', 'a b', 'a' * 161, 'a?b', '非英文']) {
      expect(_error(models: [invalid]), isNotNull);
    }
    expect(_error(models: List.generate(96, (i) => 'm$i')), isNull);
    expect(_error(models: List.generate(97, (i) => 'm$i')), isNotNull);
  });

  test('name uses Unicode scalars while password and credential limits use bytes', () {
    expect(_error(label: '🌱' * 64), isNull);
    expect(_error(label: '🌱' * 65), isNotNull);
    expect(_error(label: 'a\u0001b'), isNotNull);
    expect(_error(secret: '🌱' * 1024), isNull);
    expect(_error(secret: '🌱' * 1025), isNotNull);
    expect(_error(secret: 'a b'), isNotNull);
    expect(_error(secret: 'a\u0007b'), isNotNull);
    final value = '🌱' * 128;
    expect(passwordError('a', value, value), isNull);
    expect(passwordError('a', '$value ', '$value '), isNotNull);
    expect(passwordError('a', ' a ', ' a '), isNotNull);
  });

  test('cloud pair and region checks follow edit and replacement rules', () {
    expect(_error(region: 'ap-test'), isNull);
    expect(_error(region: 'ap-test', requiredKeys: true), isNotNull);
    expect(_error(region: 'ap-test', access: 'a'), isNotNull);
    expect(_error(region: 'ap-test', secret: 'b'), isNotNull);
    expect(_error(region: 'cn-1', access: 'a', secret: 'b', requiredKeys: true), isNull);
    for (final bad in ['', 'a', 'CN-test', 'a b', '0-test', 'x' * 64]) {
      expect(_error(region: bad), isNotNull);
    }
  });
}

String? _error({
  String label = '测试',
  String url = 'https://example.invalid',
  String? region,
  List<String> models = const [],
  String access = '',
  String secret = '',
  bool requiredKeys = false,
}) {
  return connectionError(
    label: label,
    endpoint: baseUrl(url),
    protocol: region == null ? 'chat' : 'ecs',
    region: region ?? '',
    models: models,
    access: access,
    secret: secret,
    cloud: region != null,
    requireKeys: requiredKeys,
  );
}
