import 'dart:async';
import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:suixing_assistant/bridge.dart';
import 'package:suixing_assistant/src/session.dart';
import 'package:suixing_assistant/src/store.dart';

import 'loopback.dart';

class MemoryStore implements SessionStore {
  String? record;
  bool failWrites = false;
  bool failReads = false;

  @override
  Future<String?> read() async {
    if (failReads) throw StateError('test storage');
    return record;
  }

  @override
  Future<void> write(String? record) async {
    if (failWrites && record != null) throw StateError('test storage');
    this.record = record;
  }
}

void main() {
  late MemoryStore store;
  late List<String> notices;
  late AppSession session;
  late String address;
  late String ticket;
  late List<String> calls;
  late bool rejectLogin;
  late bool invalidated;
  late bool rejectLogout;
  late bool includeCookie;
  late int account;
  late Completer<void> watchStarted;
  late Completer<int> releaseWatch;

  AppSession create() => AppSession(store, onSignedOut: notices.add);

  Future<void> login([String path = 'login']) async {
    await session.api(path, {'Name': '测试用户', 'Password': uuidV4(), 'Code': ''});
    await session.refresh();
    expect(session.signedIn, isTrue);
  }

  setUp(() async {
    store = MemoryStore();
    notices = [];
    session = create();
    calls = [];
    account = 1;
    ticket = uuidV4();
    rejectLogin = false;
    invalidated = false;
    rejectLogout = false;
    includeCookie = true;
    watchStarted = Completer<void>();
    releaseWatch = Completer<int>();
    address = await listen((req, body) async {
      final path = req.uri.path.substring('/api/'.length);
      calls.add(path);
      final authenticated = req.cookies.length == 1 &&
          req.cookies.single.name == 'sui_sid' &&
          req.cookies.single.value == ticket;
      switch (path) {
        case 'state':
          return snapshot(signedIn: authenticated && !invalidated, id: account);
        case 'login':
        case 'register':
        case 'setup':
          if (rejectLogin) {
            req.response.statusCode = 401;
            return {};
          }
          ticket = uuidV4();
          if (includeCookie) issue(req, ticket);
          return {'ok': true};
        case 'chat/watch':
          expect(authenticated, isTrue);
          watchStarted.complete();
          req.response.statusCode = await releaseWatch.future;
          return {'Turn': {}};
        case 'logout':
          expect(authenticated, isTrue);
          if (rejectLogout) req.response.statusCode = 503;
          return {'ok': !rejectLogout};
        default:
          if (!authenticated || invalidated) req.response.statusCode = 401;
          return {'ok': true};
      }
    });
  });

  test('first run is idle, then setup, register and login survive cold start', () async {
    expect(await session.restore(), isFalse);
    expect(calls, isEmpty);
    await session.connect(address);
    for (final path in ['setup', 'register', 'login']) {
      await login(path);
      expect((jsonDecode(store.record!) as Json).keys,
          unorderedEquals(['origin', 'sid', 'expires']));
      session = create();
      expect(await session.restore(), isTrue);
      expect(session.state['User']['ID'], 1);
      expect(session.state['Profiles'], isNotEmpty);
      expect(await session.api('chat/list', {}), {'ok': true});
      await session.api('logout', {});
      expect(session.signedIn, isFalse);
      expect(session.state.containsKey('Profiles'), isFalse);
      expect(jsonDecode(store.record!), {'origin': address});
      session = create();
      expect(await session.restore(), isTrue);
      expect(session.signedIn, isFalse);
    }
  });

  test('switching just the port never carries or resurrects a session', () async {
    await session.connect(address);
    await login();
    final second = await listen((req, _) async {
      expect(req.cookies, isEmpty);
      return snapshot();
    });
    await session.connect(second);
    expect(session.signedIn, isFalse);
    expect(jsonDecode(store.record!), {'origin': second});
    await session.connect(address);
    expect(session.signedIn, isFalse);
  });

  test('login failures and missing cookies keep anonymous state', () async {
    await session.connect(address);
    rejectLogin = true;
    await expectLater(session.api('login', {}), throwsA(status(401)));
    expect(notices, isEmpty);
    rejectLogin = false;
    includeCookie = false;
    await expectLater(session.api('login', {}), throwsA(isA<ApiException>()));
    expect(session.state['Mode'], 'invite');
    expect(session.signedIn, isFalse);
    expect(jsonDecode(store.record!), {'origin': address});
  });

  test('protected 401 immediately discards old state and prevents further polls', () async {
    await session.connect(address);
    await login();
    invalidated = true;
    await expectLater(session.api('profiles/models', {}), throwsA(status(401)));
    expect(session.signedIn, isFalse);
    expect(notices, hasLength(1));
    expect(session.state.containsKey('Profiles'), isFalse);
    expect(jsonDecode(store.record!), {'origin': address});
    await expectLater(session.api('chat/watch', {}), throwsA(status(401)));
    expect(calls.last, 'profiles/models');
  });

  test('anonymous state, changed account and password invalidate the ticket', () async {
    await session.connect(address);
    await login();
    invalidated = true;
    expect((await session.refresh())['User'], isNull);
    expect(jsonDecode(store.record!), {'origin': address});
    invalidated = false;
    await login();
    account++;
    await expectLater(session.refresh(), throwsA(status(401)));
    expect(session.signedIn, isFalse);
    await login();
    await session.api('password', {'Old': uuidV4(), 'New': uuidV4()});
    expect(notices, hasLength(3));
    expect(session.signedIn, isFalse);
    expect(jsonDecode(store.record!), {'origin': address});
  });

  test('logout is local even if the server cannot confirm revocation', () async {
    await session.connect(address);
    await login();
    rejectLogout = true;
    await expectLater(session.api('logout', {}), throwsA(isA<ApiException>()));
    expect(notices, hasLength(1));
    expect(session.signedIn, isFalse);
    expect(jsonDecode(store.record!), {'origin': address});
    final cold = create();
    await cold.restore();
    expect(cold.signedIn, isFalse);
  });

  for (final code in [200, 401]) {
    test('late watch $code cannot affect a new account', () async {
      await session.connect(address);
      await login();
      final pending = session.api('chat/watch', {});
      await watchStarted.future;
      await session.api('logout', {});
      account = 2;
      await login();
      releaseWatch.complete(code);
      await expectLater(pending, throwsA(isA<ApiException>()));
      expect(session.state['User']['ID'], 2);
      expect(notices, hasLength(1));
      final cold = create();
      await cold.restore();
      expect(cold.state['User']['ID'], 2);
    });
  }

  test('expired, corrupted or unsafe records are never sent', () async {
    store.record = jsonEncode({'origin': address, 'sid': ticket, 'expires': 1});
    await session.restore();
    expect(session.signedIn, isFalse);
    expect(jsonDecode(store.record!), {'origin': address});
    for (final malformed in ['{', '{"origin":"http://example.org"}']) {
      store.record = malformed;
      expect(await create().restore(), isFalse);
      expect(store.record, isNull);
    }
    expect(calls, ['state']);
  });

  test('a storage write failure still attempts server-side logout', () async {
    await session.connect(address);
    await login();
    store.failWrites = true;
    await expectLater(session.api('logout', {}), throwsA(isA<ApiException>()));
    expect(session.signedIn, isFalse);
    expect(store.record, isNull);
    for (var retry = 0; retry < 100 && calls.last != 'logout'; retry++) {
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
    expect(calls.last, 'logout');
  });

  test('device store exceptions are sanitized and fail closed', () async {
    store.failReads = true;
    await expectLater(session.restore(), throwsA(isA<ApiException>()));
    expect(calls, isEmpty);
    store.failReads = false;
    await session.connect(address);
    store.failWrites = true;
    await expectLater(session.api('login', {}),
        throwsA(isA<ApiException>().having((e) => e.message, 'safe',
            isNot(contains('test storage')))));
    expect(store.record, isNull);
    await expectLater(session.api('chat/list', {}), throwsA(status(401)));
    expect(calls, ['state', 'login']);
  });
}
