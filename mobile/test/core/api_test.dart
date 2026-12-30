import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:suixing_assistant/bridge.dart';
import 'package:suixing_assistant/src/api.dart';

import 'loopback.dart';

void main() {
  test('UUIDs are distinct with v4 and RFC variant bits', () {
    final ids = List.generate(512, (_) => uuidV4());
    expect(ids.toSet(), hasLength(ids.length));
    expect(ids, everyElement(matches(RegExp(
      r'^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$',
    ))));
  });

  test('accepts only HTTPS origins and exact debug loopback', () {
    expect(parseOrigin(' HTTPS://Nas.EXAMPLE:8443/ ').origin,
        'https://nas.example:8443');
    expect(parseOrigin('https://nas.example:443').origin, 'https://nas.example');
    expect(parseOrigin('https://[::1]:9000').port, 9000);
    expect(parseOrigin('http://127.0.0.1:19830').port, 19830);
    for (final source in [
      '', 'nas.example', 'https://', 'http://nas.example',
      'http://localhost', 'http://127.1', 'http://[::1]',
      'http://127.0.0.1.example', 'http://127.0.0.1@nas.example',
      'http://127.0.0.1:9000/api', 'http://127.0.0.1:9000//',
      'https://@nas.example', 'https://name@nas.example',
      'https://nas..example', 'https://a:0', 'https://b:65536',
      'https://nas.example?', 'https://nas.example#',
      'https://nas.example/path/..', 'https://nas.example%2f',
      r'https://nas.example\@other.example',
    ]) {
      expect(() => parseOrigin(source), throwsA(isA<ApiException>()),
          reason: source);
    }
  });

  test('uses exact R01 headers, host, paths, empty object and JSON arrays', () async {
    late final String address;
    address = await listen((req, body) async {
      expect(req.method, 'POST');
      expect(req.headers.value('X-Assistant'), 'settings-v1');
      expect(req.headers.value('Origin'), address);
      expect(req.headers.value('Host'), Uri.parse(address).authority);
      expect(req.headers.value('Content-Type'), 'application/json');
      expect(req.headers.value('Cookie'), isNull);
      expect(req.uri.path, '/api/admin/users');
      expect(body, isEmpty);
      expect(req.contentLength, 2);
      return [{'ID': 1}];
    });
    final reply = await ApiClient(address).post('admin/users', {});
    expect(reply.data, [{'ID': 1}]);
  });

  test('rejects paths and over-limit UTF-8 bodies before transmission', () async {
    var calls = 0;
    final address = await listen((req, body) async {
      calls++;
      expect(req.contentLength, 32768);
      expect(req.uri.path, '/api/chat/send');
      return {'ok': true};
    });
    final client = ApiClient(address);
    for (final path in [
      '', '//other.example', 'https://other.example', '/api/state',
      '../state', 'chat/%2e', 'chat//list', 'state?', 'state#', 'state\n',
    ]) {
      await expectLater(client.post(path, {}), throwsA(isA<ApiException>()));
    }
    final text = '随' * 10000;
    final padding = 32768 - utf8.encode(jsonEncode({'Text': text})).length;
    final limit = text + 'x' * padding;
    await client.post('chat/send', {'Text': limit});
    await expectLater(client.post('chat/send', {'Text': '$limit!'}),
        throwsA(status(413)));
    expect(calls, 1);
  });

  test('does not follow redirects, forward a ticket or repeat chat/send', () async {
    var redirected = 0;
    final other = await listen((_, _) async {
      ++redirected;
      return {};
    });
    var attempts = 0;
    final address = await listen((req, _) async {
      attempts++;
      req.response
        ..statusCode = 307
        ..headers.set('Location', '$other/api/chat/send');
      return {};
    });
    final client = ApiClient(address);
    final ticket = Ticket(client.origin, uuidV4(),
        DateTime.now().millisecondsSinceEpoch + 60000);
    await expectLater(client.post('chat/send', {}, ticket), throwsA(status(307)));
    await expectLater(ApiClient(other).post('chat/send', {}, ticket),
        throwsA(status(401)));
    expect(ticket.validFor(Uri.parse('https://127.0.0.1:${client.origin.port}')), isFalse);
    expect(ticket.validFor(Uri.parse('https://other.example')), isFalse);
    expect(attempts, 1);
    expect(redirected, 0);
  });

  test('only accepts the exact scoped login cookie with an expiry', () async {
    final value = uuidV4();
    var headers = <String>[];
    final address = await listen((req, _) async {
      for (final header in headers) {
        req.response.headers.add('Set-Cookie', header);
      }
      return {'ok': true};
    });
    final client = ApiClient(address);
    const attrs = 'Path=/; HttpOnly; Max-Age=60';
    final valid = 'sui_sid=$value; $attrs';
    for (final header in [
      'other=$value; $attrs', 'sui_sid=$value; Path=/; Max-Age=60',
      '$valid; Domain=127.0.0.1', '$valid; Secure',
      'sui_sid=$value; Path=/; HttpOnly; Max-Age=0',
      'sui_sid=$value; Path=/api; HttpOnly; Max-Age=60',
      'sui_sid=$value; Path=/; HttpOnly',
    ]) {
      headers = [header];
      expect((await client.post('login', {})).ticket, isNull);
    }
    headers = ['other=$value; $attrs', valid];
    expect((await client.post('login', {})).ticket?.validFor(client.origin), isTrue);
    expect((await client.post('state', {})).ticket, isNull);
  });

  test('sanitizes failures, invalid responses and request encoding errors', () async {
    final marker = uuidV4();
    final address = await listen((req, _) async {
      if (req.uri.path == '/api/login') {
        req.response.statusCode = 401;
      } else {
        req.response.headers.contentType = ContentType.html;
      }
      return {'error': marker};
    });
    final client = ApiClient(address);
    final safe = isA<ApiException>().having(
        (e) => e.toString(), 'message', isNot(contains(marker)));
    await expectLater(client.post('login', {}), throwsA(allOf(status(401), safe)));
    await expectLater(client.post('state', {}), throwsA(safe));
    await expectLater(client.post('state', {'field': Object()}), throwsA(safe));
  });
}
