import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import '../../lib/screens/admin_screen.dart';

const _owner = {'ID': 1, 'Name': '小行', 'Admin': true, 'Disabled': false};
const _member = {'ID': 7, 'Name': '小林', 'Admin': false, 'Disabled': false};
const _users = {'admin/users': <String, dynamic>{}};
const _code = 'example-invite-code-01';
final _generate = find.widgetWithText(OutlinedButton, '生成单次邀请码');

class _Bridge implements AppBridge {
  @override
  final Json state = {'User': _owner, 'Mode': 'invite'};
  final calls = <Json>[];
  final notices = <String>[];
  String? page;
  Rpc? respond;

  @override
  Rpc get api => (path, body) async {
    calls.add({path: body});
    if (path == 'admin/users') return [_owner, _member];
    if (respond != null) return respond!(path, body);
    if (path == 'admin/invite') {
      final expires = DateTime.now().millisecondsSinceEpoch ~/ 1000 + 86400;
      return {'Code': _code, 'Expires': expires};
    }
    if (path == 'admin/policy') state['Mode'] = body['Mode'];
    return {'ok': true};
  };

  @override
  Future<Json> refresh() async {
    calls.add({'state': {}});
    return state;
  }

  @override
  void navigate(String target) => page = target;

  @override
  void notify(String message) => notices.add(message);

  @override
  String newRequestId() => throw UnsupportedError('unexpected request ID');
}

Future<void> _mount(WidgetTester tester, _Bridge bridge) async {
  tester.view.devicePixelRatio = 1;
  tester.view.physicalSize = const Size(390, 844);
  addTearDown(tester.view.resetDevicePixelRatio);
  addTearDown(tester.view.resetPhysicalSize);
  await tester.pumpWidget(MaterialApp(
    theme: ThemeData(splashFactory: InkRipple.splashFactory),
    home: Scaffold(body: AdminScreen(bridge: bridge)),
  ));
  await tester.pumpAndSettle();
}

Future<void> _tap(WidgetTester tester, String label) async {
  await tester.tap(find.text(label));
  await tester.pump();
  // 确认框或请求未结束时，底层进度条会持续动画。
  await tester.pump(const Duration(milliseconds: 400));
}

void main() {
  testWidgets('访客、普通账号和已停用管理员均不加载用户，可返回对话', (tester) async {
    for (final user in [null, _member, {..._owner, 'Disabled': true}]) {
      final bridge = _Bridge()..state['User'] = user;
      await _mount(tester, bridge);
      expect(find.text('需要管理员权限'), findsOneWidget);
      expect(find.text('注册方式'), findsNothing);
      await _tap(tester, '返回对话');
      expect(bridge.page, 'chat');
      expect(bridge.calls, isEmpty);
    }
  });

  testWidgets('开放注册需确认，取消保留原策略，保存后刷新并可改回仅限邀请', (tester) async {
    final bridge = _Bridge();
    await _mount(tester, bridge);
    await _tap(tester, '开放注册');
    expect(tester.widget<OutlinedButton>(_generate).onPressed, isNull);
    await _tap(tester, '保存注册方式');
    expect(find.textContaining('未使用的邀请码将全部失效'), findsOneWidget);
    await _tap(tester, '取消');
    expect(bridge.calls, [_users]);
    expect(find.text('当前设置 · 仅限邀请'), findsOneWidget);
    await _tap(tester, '保存注册方式');
    await _tap(tester, '确认更改');
    expect(find.text('当前设置 · 开放注册'), findsOneWidget);
    expect(_generate, findsNothing);
    await _tap(tester, '仅限邀请');
    await _tap(tester, '保存注册方式');
    expect(_generate, findsOneWidget);
    expect(bridge.calls, [
      _users,
      {'admin/policy': {'Mode': 'open'}},
      {'state': {}},
      {'admin/policy': {'Mode': 'invite'}},
      {'state': {}},
    ]);
  });

  testWidgets('显示单次邀请码，取消撤销保留，确认撤销清除', (tester) async {
    final bridge = _Bridge();
    await _mount(tester, bridge);
    await _tap(tester, '生成单次邀请码');
    expect(find.text(_code), findsOneWidget);
    expect(find.text('生成单次邀请码'), findsNothing);
    await _tap(tester, '撤销全部未用邀请码');
    await _tap(tester, '取消');
    expect(bridge.calls, [_users, {'admin/invite': {}}]);
    expect(find.text(_code), findsOneWidget);
    await _tap(tester, '撤销全部未用邀请码');
    await _tap(tester, '确认撤销');
    expect(find.text(_code), findsNothing);
    expect(find.text('生成单次邀请码'), findsOneWidget);
    expect(bridge.calls, [_users, {'admin/invite': {}}, {'admin/revoke': {}}]);
  });

  testWidgets('隐藏和到期都只清除本地邀请码', (tester) async {
    final bridge = _Bridge();
    await _mount(tester, bridge);
    await _tap(tester, '生成单次邀请码');
    await _tap(tester, '隐藏邀请码');
    expect(find.text(_code), findsNothing);
    await _tap(tester, '生成单次邀请码');
    await tester.pump(const Duration(hours: 23));
    expect(find.text(_code), findsOneWidget);
    await tester.pump(const Duration(hours: 1));
    expect(find.text(_code), findsNothing);
    expect(bridge.calls, [_users, {'admin/invite': {}}, {'admin/invite': {}}]);
  });

  testWidgets('只有普通账号可停用，确认前不写入，重新启用发送相同 ID', (tester) async {
    final bridge = _Bridge();
    await _mount(tester, bridge);
    expect(find.text('管理员 · 已启用 · 当前账号'), findsOneWidget);
    expect(find.text('停用'), findsOneWidget);
    await _tap(tester, '停用');
    expect(find.textContaining('「小林」将退出所有设备'), findsOneWidget);
    await _tap(tester, '取消');
    expect(bridge.calls, [_users]);
    await _tap(tester, '停用');
    await _tap(tester, '确认停用');
    expect(find.text('普通账号 · 已停用'), findsOneWidget);
    await _tap(tester, '启用');
    expect(find.text('普通账号 · 已启用'), findsOneWidget);
    expect(bridge.calls, [
      _users,
      {'admin/status': {'ID': 7, 'Disabled': true}},
      {'admin/status': {'ID': 7, 'Disabled': false}},
    ]);
  });

  testWidgets('生成邀请码遇到策略冲突，重试仅刷新状态和用户', (tester) async {
    final bridge = _Bridge()
      ..respond = (_, _) async => throw const ApiException('操作冲突，请刷新后确认当前状态', 409);
    await _mount(tester, bridge);
    await _tap(tester, '生成单次邀请码');
    expect(bridge.notices, hasLength(1));
    expect(tester.widget<OutlinedButton>(_generate).onPressed, isNull);
    bridge.state['Mode'] = 'closed';
    await tester.tap(find.textContaining('点击重试刷新'));
    await tester.pumpAndSettle();
    expect(find.text('当前设置 · 关闭注册'), findsOneWidget);
    expect(find.text('生成单次邀请码'), findsNothing);
    expect(bridge.calls, [_users, {'admin/invite': {}}, {'state': {}}, _users]);
  });

  testWidgets('确认期间管理员身份失效，不再提交停用请求', (tester) async {
    final bridge = _Bridge();
    await _mount(tester, bridge);
    await _tap(tester, '停用');
    bridge.state['User'] = null;
    await _tap(tester, '确认停用');
    expect(bridge.calls, [_users]);
    expect(bridge.notices, isEmpty);
  });

  testWidgets('离开管理页后保存才返回，不再刷新或提示成功', (tester) async {
    final pending = Completer<Json>();
    final bridge = _Bridge()
      ..state['Mode'] = 'closed'
      ..respond = (_, _) => pending.future;
    await _mount(tester, bridge);
    await _tap(tester, '仅限邀请');
    await _tap(tester, '保存注册方式');
    await tester.pumpWidget(const SizedBox.shrink());
    pending.complete({'ok': true});
    await tester.pumpAndSettle();
    expect(bridge.calls, [_users, {'admin/policy': {'Mode': 'invite'}}]);
    expect(bridge.notices, isEmpty);
  });
}
