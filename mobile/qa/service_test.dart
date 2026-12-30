// Run explicitly with SUI_TEST_SERVER pointing to a freshly built Go binary.
// Never connect to a supplied URL or reuse a user's data or credentials.
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:suixing_assistant/bridge.dart';
import 'package:suixing_assistant/src/session.dart';
import 'package:suixing_assistant/src/store.dart';

class _Store implements SessionStore {
  String? _value;

  @override
  Future<String?> read() async => _value;

  @override
  Future<void> write(String? record) async {
    _value = record;
  }
}

Future<({String origin, String code})> _start() async {
  final binary = Platform.environment['SUI_TEST_SERVER'];
  if (binary == null || !File(binary).existsSync()) {
    fail('Set SUI_TEST_SERVER to a local Go executable.');
  }
  final temp = await Directory.systemTemp.createTemp('suixing-mobile-');
  addTearDown(() => temp.delete(recursive: true));
  final socket = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
  final port = socket.port;
  await socket.close();
  final origin = 'http://127.0.0.1:$port';
  final server = await Process.start(
    File(binary).absolute.path,
    const [],
    workingDirectory: temp.path,
    includeParentEnvironment: false,
    environment: {
      if (Platform.isWindows) 'SystemRoot': Platform.environment['SystemRoot']!,
      'PORT': '$port',
      'PUBLIC_ORIGIN': origin,
      'DATA_DIR': '${temp.path}/data',
      'KEY_DIR': '${temp.path}/private',
      'SUI_CVM_ENABLED': '0',
    },
  );
  addTearDown(() async {
    server.kill();
    await server.exitCode;
  });
  server.stdout.drain<void>();
  server.stderr.drain<void>();
  final code = File('${temp.path}/private/initialize.txt');
  for (var i = 0; i < 100; i++) {
    if (await code.exists()) {
      final value = (await code.readAsString()).trim();
      if (value.length == 24) return (origin: origin, code: value);
    }
    await Future<void>.delayed(const Duration(milliseconds: 50));
  }
  fail('The isolated server did not finish setup.');
}

void main() {
  test('Flutter 与 Go 联调，初始化、恢复、邀请、独立资料与账号停用', () async {
    final service = await _start();
    final store = _Store();
    AppSession create(_Store storage) => AppSession(storage, onSignedOut: (_) {});
    final first = create(store);
    await first.connect(service.origin);
    expect(first.state['Setup'], isTrue);
    await first.api('setup', {
      'Name': '本机管理员',
      'Password': '🙂${uuidV4()}',
      'Code': service.code,
    });
    await first.refresh();
    expect(first.state['User']['Admin'], isTrue);
    final admin = create(store);
    expect(await admin.restore(), isTrue);
    expect(admin.signedIn, isTrue);
    expect((await admin.api('jobs/config', {}))['Enabled'], isFalse);
    final provider = (admin.state['Providers'] as List)
        .singleWhere((p) => p['ID'] == 'deepseek');
    final secret = uuidV4();
    final saved = await admin.api('profiles/save', {
      'ID': '',
      'Label': '离线连接',
      'Provider': provider['ID'],
      'Endpoint': provider['Endpoint'],
      'Protocol': provider['Protocol'],
      'Models': ['offline'],
      'Secret': secret,
    });
    await admin.api('profiles/select', {'ID': saved['ID'], 'Model': 'offline'});
    await admin.refresh();
    expect(admin.state['Profiles'].single['Selected'], 'offline');
    expect(jsonEncode(admin.state).contains(secret), isFalse);
    const text = '离线笔记 📚';
    await admin.api('memory/save', {'ID': '', 'Text': text});
    final encoded = base64Encode(utf8.encode(text));
    final file = await admin.api('files/put', {'Name': '笔记.txt', 'Data': encoded});
    expect((await admin.api('files/read', file))['Data'], encoded);

    await admin.api('admin/policy', {'Mode': 'invite'});
    final invite = await admin.api('admin/invite', {});
    final guest = create(_Store());
    await guest.connect(service.origin);
    await guest.api('register', {
      'Name': '本机访客',
      'Password': uuidV4(),
      'Code': invite['Code'],
    });
    await guest.refresh();
    expect(guest.state['User']['Admin'], isFalse);
    expect(guest.state['Profiles'], isEmpty);
    for (final path in ['memory/list', 'files/list']) {
      expect((await guest.api(path, {}))['Items'], isEmpty);
    }
    final users = await admin.api('admin/users', {}) as List;
    expect(users, hasLength(2));
    await admin.api('admin/status', {
      'ID': guest.state['User']['ID'],
      'Disabled': true,
    });
    await expectLater(guest.api('memory/list', {}), throwsA(
      isA<ApiException>().having((e) => e.status, 'status', 401),
    ));
    expect(guest.signedIn, isFalse);
    expect((await admin.api('memory/list', {}))['Items'].single['Text'], text);
    await admin.api('logout', {});
    final restored = create(store);
    expect(await restored.restore(), isTrue);
    expect(restored.signedIn, isFalse);
  });
}
