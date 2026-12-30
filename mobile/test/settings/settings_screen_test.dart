import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import '../../lib/screens/settings_screen.dart';

String _sample(int length, [int code = 120]) =>
    String.fromCharCodes(List<int>.filled(length, code));

Json _provider(String id, String kind, String protocol, String title, [String region = '']) => {
  'ID': id,
  'Title': title,
  'Kind': kind,
  'Protocol': protocol,
  'Endpoint': 'https://$id.example.invalid/v1',
  'Region': region,
};

final _providers = [
  _provider('source', 'model', 'responses', '工作模型'),
  _provider('second', 'model', 'messages', '备用服务'),
  _provider('north', 'cloud', 'cvm', '云区一', 'ap-test'),
  _provider('west', 'cloud', 'ecs', '云区二', 'cn-test'),
];

Json _profile(int index, {bool canList = false, bool selected = false}) {
  final provider = _providers[index];
  final cloud = provider['Kind'] == 'cloud';
  return {
    'ID': 'item-$index',
    'Provider': provider['ID'],
    'Label': '连接 $index',
    'Endpoint': provider['Endpoint'],
    'Protocol': provider['Protocol'],
    'Region': provider['Region'],
    'Models': cloud ? <String>[] : ['first', 'second/model'],
    'Default': selected,
    'Selected': selected && !cloud ? 'first' : '',
    'CanList': canList,
  };
}

class _Bridge implements AppBridge {
  _Bridge([List<Json> profiles = const []]) : state = {
    'User': {'ID': 9, 'Name': '测试用户', 'Admin': true, 'Disabled': false},
    'Providers': _providers,
    'Profiles': profiles,
  };

  @override
  final Json state;
  final calls = <String>[];
  final notices = <String>[];
  Json? last;
  Rpc? handle;
  bool failRefresh = false;
  void Function()? onRefresh;

  @override
  Rpc get api => (path, body) async {
    calls.add(path);
    last = body;
    if (handle != null) return handle!(path, body);
    if (path == 'profiles/save') return {'ID': 'new'};
    if (path == 'profiles/models') {
      return {'Models': ['first', 'third', 'third', 'bad id'], 'More': true};
    }
    return {'ok': true};
  };

  @override
  Future<Json> refresh() async {
    calls.add('refresh');
    if (failRefresh) throw StateError('offline');
    onRefresh?.call();
    return state;
  }

  @override
  void navigate(String page) => calls.add('navigate/$page');

  @override
  void notify(String message) => notices.add(message);

  @override
  String newRequestId() => throw UnsupportedError('unexpected');
}

Future<void> _mount(WidgetTester tester, _Bridge bridge, {double width = 390}) async {
  tester.view.devicePixelRatio = 1;
  tester.view.physicalSize = Size(width, 844);
  addTearDown(tester.view.resetDevicePixelRatio);
  addTearDown(tester.view.resetPhysicalSize);
  await tester.pumpWidget(MaterialApp(home: SettingsScreen(bridge: bridge)));
  await tester.pumpAndSettle();
}

Finder _field(String name) => find.byWidgetPredicate(
  (w) => w is TextField && w.decoration?.labelText == name,
  description: 'field $name',
);

TextField _input(WidgetTester tester, String label) => tester.widget<TextField>(_field(label));

Future<void> _tap(WidgetTester tester, Object target, {bool settle = true}) async {
  final finder = target is Finder ? target : find.text(target as String);
  await tester.ensureVisible(finder);
  await tester.pump();
  await tester.tap(finder);
  if (settle) {
    await tester.pumpAndSettle();
  } else {
    await tester.pump();
  }
}

Future<void> _enter(WidgetTester tester, String field, String value) async {
  await tester.ensureVisible(_field(field));
  await tester.enterText(_field(field), value);
  await tester.pumpAndSettle();
}

void _private(WidgetTester tester, String label) {
  final field = _input(tester, label);
  expect(field.obscureText, isTrue);
  expect(field.enableSuggestions, isFalse);
  expect(field.enableIMEPersonalizedLearning, isFalse);
  expect(field.autofillHints, isNull);
  expect(field.controller!.text.isEmpty, isTrue);
}

void main() {
  testWidgets('missing services and guest state still offer navigation', (tester) async {
    final bridge = _Bridge()..state.remove('Providers')..state.remove('Profiles');
    await _mount(tester, bridge);
    expect(find.textContaining('暂没有可用'), findsOneWidget);
    expect(find.text('添加模型连接'), findsNothing);
    await _tap(tester, find.byTooltip('返回对话'));
    await _tap(tester, '账号');
    expect(find.text('测试用户'), findsOneWidget);
    expect(find.text('管理员'), findsOneWidget);
    bridge.state['User'] = null;
    await tester.pumpWidget(MaterialApp(home: SettingsScreen(bridge: bridge)));
    await _tap(tester, '前往登录');
    expect(bridge.calls, ['navigate/chat', 'navigate/auth']);
  });

  testWidgets('change password checks length and confirmation, then invalidates login', (tester) async {
    final bridge = _Bridge();
    bridge.onRefresh = () => bridge.state['User'] = null;
    await _mount(tester, bridge);
    await _tap(tester, '账号');
    await _tap(tester, '修改密码');
    for (final field in ['原密码', '新密码', '确认新密码']) {
      _private(tester, field);
    }
    await _enter(tester, '原密码', _sample(13));
    await _enter(tester, '新密码', _sample(11));
    await _tap(tester, '修改密码并退出');
    expect(find.textContaining('新密码至少 12'), findsWidgets);
    await _enter(tester, '新密码', _sample(14, 121));
    await _tap(tester, '修改密码并退出');
    expect(find.textContaining('不一致'), findsOneWidget);
    expect(bridge.calls, isEmpty);
    await _enter(tester, '确认新密码', _sample(14, 121));
    await _tap(tester, '修改密码并退出');
    expect(bridge.calls, ['password', 'refresh', 'navigate/auth']);
    expect(bridge.last!.keys, unorderedEquals(['Old', 'New']));
    expect(bridge.last!['Old'] == _sample(13), isTrue);
    expect(bridge.last!['New'] == _sample(14, 121), isTrue);
  });

  testWidgets('logout returns to auth even if state refresh fails', (tester) async {
    final bridge = _Bridge()..failRefresh = true;
    await _mount(tester, bridge);
    await _tap(tester, '账号');
    await _tap(tester, '退出登录');
    expect(bridge.last, isEmpty);
    expect(bridge.calls, ['logout', 'refresh', 'navigate/auth']);
    expect(find.text('测试用户'), findsNothing);
    expect(find.text('前往登录'), findsOneWidget);
  });

  testWidgets('provider presets and model save use only the specified fields', (tester) async {
    final bridge = _Bridge();
    await _mount(tester, bridge);
    await _tap(tester, '添加模型连接');
    _private(tester, 'API Key');
    expect(_field('地域 ID'), findsNothing);
    expect(find.text('读取模型列表'), findsNothing);
    await _enter(tester, '连接名称', '  日常  ');
    await _enter(tester, 'API Key', _sample(17));
    await _tap(tester, '工作模型');
    await _tap(tester, find.text('备用服务').last);
    _private(tester, 'API Key');
    expect(_input(tester, 'Base URL').controller!.text, _providers[1]['Endpoint']);
    expect(find.text('messages'), findsOneWidget);
    await _enter(tester, 'Base URL', 'https://example.invalid/v1/models');
    await _tap(tester, '保存连接');
    expect(find.textContaining('移除 /models'), findsOneWidget);
    await _enter(tester, 'Base URL', ' https://example.invalid/v1/// ');
    await _enter(tester, '模型 ID', ' first ,second/model\nfirst，third ');
    await _tap(tester, '保存连接');
    expect(bridge.calls, isEmpty);
    await _enter(tester, 'API Key', _sample(19));
    await _tap(tester, '保存连接');
    expect(bridge.calls, ['profiles/save', 'refresh']);
    final body = Json.of(bridge.last!);
    expect(body.remove('Secret') == _sample(19), isTrue);
    expect(body, {
      'ID': '', 'Provider': 'second', 'Label': '日常',
      'Endpoint': 'https://example.invalid/v1', 'Protocol': 'messages',
      'AccessID': '', 'Region': '', 'Models': ['first', 'second/model', 'third'],
    });
  });

  testWidgets('default model belongs to the chosen connection and reflects refreshed state', (tester) async {
    final bridge = _Bridge([_profile(0, canList: true), _profile(1, canList: true)]);
    bridge.onRefresh = () => bridge.state['Profiles'] = [
      _profile(0, canList: true),
      {..._profile(1, canList: true, selected: true), 'Selected': 'second/model'},
    ];
    await _mount(tester, bridge);
    await _tap(tester, find.text('选择模型').last);
    await _tap(tester, 'second/model');
    expect(bridge.last, {'ID': 'item-1', 'Model': 'second/model'});
    expect(bridge.calls, ['profiles/select', 'refresh']);
    expect(find.text('second/model'), findsOneWidget);
  });

  testWidgets('manual-only connection cannot list and never reads stored credentials', (tester) async {
    final bridge = _Bridge([
      {..._profile(0, selected: true), 'AccessID': _sample(15), 'Secret': _sample(23)},
    ]);
    await _mount(tester, bridge);
    await _tap(tester, '编辑');
    _private(tester, 'API Key');
    expect(find.text('读取模型列表'), findsNothing);
    expect(find.text(_sample(15)), findsNothing);
    expect(find.text(_sample(23)), findsNothing);
    await _enter(tester, '模型 ID', '');
    expect(find.textContaining('清除默认模型'), findsOneWidget);
    await _enter(tester, 'Base URL', '${_providers[0]['Endpoint']}/');
    await _tap(tester, '保存连接');
    expect(bridge.calls, ['profiles/save', 'refresh']);
    expect(bridge.last!['Secret'] == '', isTrue);
    expect(bridge.last!['Models'], isEmpty);
    expect(bridge.last!['ID'], 'item-0');
  });

  testWidgets('discovery adds valid choices without discarding manual models or auto-saving', (tester) async {
    final bridge = _Bridge([_profile(0, canList: true)]);
    await _mount(tester, bridge);
    await _tap(tester, '编辑');
    await _tap(tester, '读取模型列表');
    expect(bridge.last, {'ID': 'item-0'});
    expect(find.textContaining('部分列表'), findsOneWidget);
    expect(find.text('bad id'), findsNothing);
    await _tap(tester, 'third');
    expect(bridge.calls, ['profiles/models']);
    await _tap(tester, '保存连接');
    expect(bridge.last!['Models'], ['first', 'second/model', 'third']);
    expect(bridge.calls, ['profiles/models', 'profiles/save', 'refresh']);
  });

  testWidgets('endpoint and protocol changes each require new keys and block discovery', (tester) async {
    final bridge = _Bridge([_profile(0, canList: true)]);
    await _mount(tester, bridge);
    await _tap(tester, '编辑');
    await _enter(tester, 'Base URL', 'https://other.example.invalid');
    await _tap(tester, '读取模型列表');
    await _tap(tester, '保存连接');
    expect(find.textContaining('重填 API Key'), findsOneWidget);
    await _enter(tester, 'Base URL', _providers[0]['Endpoint']);
    await _tap(tester, 'responses');
    await _tap(tester, find.text('chat').last);
    await _tap(tester, '保存连接');
    expect(bridge.calls, isEmpty);
    await _enter(tester, 'API Key', _sample(16));
    await _tap(tester, '保存连接');
    expect(bridge.last!['Protocol'], 'chat');
    expect(bridge.last!['Secret'] == _sample(16), isTrue);
    expect(bridge.calls, ['profiles/save', 'refresh']);
  });

testWidgets('new clouds use provider protocols and never reuse credentials across providers', (tester) async {
    final bridge = _Bridge();
    await _mount(tester, bridge);
    await _tap(tester, '云连接');
    await _tap(tester, '添加云连接');
    expect(_field('API Key'), findsNothing);
    expect(_field('模型 ID'), findsNothing);
    expect(find.text('读取模型列表'), findsNothing);
    for (final label in ['SecretId', 'SecretKey']) {
      _private(tester, label);
      await _enter(tester, label, _sample(15));
    }
    await _tap(tester, '云区一');
    await _tap(tester, find.text('云区二').last);
    _private(tester, 'AccessKey ID');
    _private(tester, 'AccessKey Secret');
    expect(_input(tester, '地域 ID').controller!.text, 'cn-test');
    await _enter(tester, '连接名称', '云端');
    await _enter(tester, 'AccessKey ID', _sample(16));
    await _tap(tester, '保存连接');
    expect(bridge.calls, isEmpty);
    expect(find.textContaining('同时填写'), findsOneWidget);
    await _enter(tester, 'AccessKey Secret', _sample(23));
    await _tap(tester, '保存连接');
    final body = Json.of(bridge.last!);
    expect(body.remove('AccessID') == _sample(16), isTrue);
    expect(body.remove('Secret') == _sample(23), isTrue);
    expect(body, {
      'ID': '', 'Provider': 'west', 'Label': '云端', 'Region': 'cn-test',
      'Endpoint': _providers[3]['Endpoint'], 'Protocol': 'ecs', 'Models': [],
    });
    expect(bridge.calls, ['profiles/save', 'refresh']);
  });

  testWidgets('cloud edit preserves blank pair and requires both when region changes', (tester) async {
    final bridge = _Bridge([
      {..._profile(2, canList: true), 'AccessID': _sample(12), 'Secret': _sample(14)},
    ]);
    await _mount(tester, bridge);
    await _tap(tester, '云连接');
    await _tap(tester, '编辑');
    _private(tester, 'SecretId');
    _private(tester, 'SecretKey');
    expect(find.text('读取模型列表'), findsNothing);
    await _enter(tester, '连接名称', '只改名称');
    await _tap(tester, '保存连接');
    expect(bridge.last!['AccessID'] == '' && bridge.last!['Secret'] == '', isTrue);
    await _tap(tester, '编辑');
    await _enter(tester, '地域 ID', 'ap-new');
    await _tap(tester, '保存连接');
    expect(find.textContaining('请重填'), findsOneWidget);
    await _enter(tester, 'SecretKey', _sample(21));
    await _tap(tester, '保存连接');
    expect(bridge.calls, ['profiles/save', 'refresh']);
    await _enter(tester, 'SecretId', _sample(19));
    await _tap(tester, '保存连接');
    expect(bridge.last!['Region'], 'ap-new');
    expect(bridge.last!['Protocol'], 'cvm');
    expect(bridge.last!['AccessID'] == _sample(19), isTrue);
    expect(bridge.last!['Secret'] == _sample(21), isTrue);
    expect(bridge.calls, ['profiles/save', 'refresh', 'profiles/save', 'refresh']);
  });

  testWidgets('cloud selection sends empty Model and deletion requires confirmation', (tester) async {
    final bridge = _Bridge([_profile(2)]);
    await _mount(tester, bridge);
    await _tap(tester, '云连接');
    await _tap(tester, '设为默认');
    expect(bridge.last, {'ID': 'item-2', 'Model': ''});
    await _tap(tester, find.byTooltip('删除连接'));
    await _tap(tester, '取消');
    expect(bridge.calls, ['profiles/select', 'refresh']);
    await _tap(tester, find.byTooltip('删除连接'));
    await _tap(tester, '确认删除');
    expect(bridge.last, {'ID': 'item-2'});
    expect(bridge.calls, ['profiles/select', 'refresh', 'profiles/delete', 'refresh']);
  });

  testWidgets('failed refresh after saving is retried without repeating the write', (tester) async {
    final bridge = _Bridge([_profile(0)])..failRefresh = true;
    await _mount(tester, bridge);
    await _tap(tester, '编辑');
    await _tap(tester, '保存连接');
    expect(find.text('保存连接'), findsNothing);
    expect(find.textContaining('连接状态待更新'), findsOneWidget);
    bridge.failRefresh = false;
    await _tap(tester, find.byTooltip('刷新'));
    expect(bridge.calls, ['profiles/save', 'refresh', 'refresh']);
    expect(find.text('编辑'), findsOneWidget);
  });

  testWidgets('API errors are not echoed and failed saving stays in the editor', (tester) async {
    final bridge = _Bridge([_profile(0, canList: true)])
      ..handle = (path, body) async => throw StateError(_sample(24));
    await _mount(tester, bridge);
    await _tap(tester, '编辑');
    await _tap(tester, '读取模型列表');
    expect(find.textContaining('读取失败'), findsOneWidget);
    await _enter(tester, 'API Key', _sample(24));
    await _tap(tester, '保存连接');
    expect(find.text('编辑连接'), findsOneWidget);
    expect(bridge.calls, ['profiles/models', 'profiles/save']);
    expect(bridge.notices.single.contains(_sample(24)), isFalse);
    expect(find.byWidgetPredicate((w) => w is Text && (w.data ?? '').contains(_sample(24))), findsNothing);
    await _tap(tester, find.byTooltip('取消'));
    await _tap(tester, '编辑');
    _private(tester, 'API Key');
  });

  testWidgets('late results do not reach another account', (tester) async {
    final result = Completer<Json>();
    final bridge = _Bridge([_profile(0, canList: true)])
      ..handle = (path, body) => result.future;
    await _mount(tester, bridge);
    await _tap(tester, '编辑');
    await _tap(tester, '读取模型列表');
    bridge.state['User'] = {'ID': 12, 'Name': '新账号'};
    bridge.state['Profiles'] = <Json>[];
    await tester.pumpWidget(MaterialApp(home: SettingsScreen(bridge: bridge)));
    result.complete({'Models': ['old-model'], 'More': false});
    await tester.pumpAndSettle();
    expect(find.text('old-model'), findsNothing);
    expect(find.text('编辑连接'), findsNothing);
    expect(bridge.notices, isEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets('only one write is in flight and disposed pages cannot refresh', (tester) async {
    final result = Completer<Json>();
    final bridge = _Bridge([_profile(0)])..handle = (path, body) => result.future;
    await _mount(tester, bridge);
    await _tap(tester, '编辑');
    await _tap(tester, '保存连接', settle: false);
    expect(find.byType(LinearProgressIndicator), findsOneWidget);
    await tester.tap(find.text('保存连接'), warnIfMissed: false);
    await tester.pumpWidget(const SizedBox.shrink());
    result.complete({'ID': 'item-0'});
    await tester.pumpAndSettle();
    expect(bridge.calls, ['profiles/save']);
    expect(bridge.notices, isEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets('320 wide phone handles long content, keyboard and cancelling a draft', (tester) async {
    final bridge = _Bridge([
      {..._profile(0, selected: true), 'Label': _sample(64), 'Selected': _sample(160),
       'Models': [_sample(160)], 'Endpoint': 'https://example.invalid/${_sample(430)}'},
    ]);
    await _mount(tester, bridge, width: 320);
    await _tap(tester, '编辑');
    tester.view.viewInsets = const FakeViewPadding(bottom: 360);
    addTearDown(tester.view.resetViewInsets);
    await tester.pumpAndSettle();
    await _enter(tester, 'API Key', _sample(255));
    await _enter(tester, '模型 ID', List.generate(96, (i) => 'model-$i').join('\n'));
    await tester.ensureVisible(find.text('保存连接'));
    await tester.pumpAndSettle();
    expect(tester.getCenter(find.text('保存连接')).dy, lessThan(844 - 360));
    expect(tester.takeException(), isNull);
    tester.view.resetViewInsets();
    await tester.pumpAndSettle();
    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();
    await _tap(tester, '编辑');
    _private(tester, 'API Key');
    expect(bridge.calls, isEmpty);
  });
}
