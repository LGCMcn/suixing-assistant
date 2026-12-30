import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import '../../lib/screens/auth_screen.dart';

class _Bridge implements AppBridge {
  _Bridge({String mode = 'closed', bool setup = false})
    : state = {'Mode': mode, 'Setup': setup, 'User': null};

  @override
  Json state;
  final events = <String>[];
  final bodies = <Json>[];
  Future<Json> Function()? respond;
  Future<Json> Function()? reload;

  @override
  Rpc get api => (path, body) async {
    events.add(path);
    bodies.add(body);
    return respond == null ? <String, dynamic>{'ok': true} : await respond!();
  };

  @override
  Future<Json> refresh() async {
    events.add('refresh');
    state = reload == null
        ? {
            ...state,
            'Setup': false,
            'User': {'ID': 1, 'Name': '小行', 'Admin': false, 'Disabled': false},
          }
        : await reload!();
    return state;
  }

  @override
  void navigate(String page) => events.add('navigate/$page');

  @override
  void notify(String message) => events.add('notify');

  @override
  String newRequestId() => throw UnsupportedError('Auth needs no request ID');
}

final _fields = find.byType(TextField);
final _primary = find.byType(FilledButton);
final _password = '🙂' * 12;
final _code = 'x' * 24;

Future<void> _mount(
  WidgetTester tester,
  _Bridge bridge, {
  Size size = const Size(390, 844),
}) async {
  tester.view.devicePixelRatio = 1;
  tester.view.physicalSize = size;
  addTearDown(tester.view.resetDevicePixelRatio);
  addTearDown(tester.view.resetPhysicalSize);
  await tester.pumpWidget(MaterialApp(home: AuthScreen(bridge: bridge)));
  await tester.pumpAndSettle();
}

TextField _field(WidgetTester tester, int index) =>
    tester.widget<TextField>(_fields.at(index));

Future<void> _enter(WidgetTester tester, int index, String value) async {
  await tester.ensureVisible(_fields.at(index));
  await tester.enterText(_fields.at(index), value);
  await tester.pump();
}

Future<void> _fill(WidgetTester tester) async {
  await _enter(tester, 0, '  小行  ');
  await _enter(tester, 1, _password);
  if (_fields.evaluate().length >= 3) await _enter(tester, 2, _password);
  if (_fields.evaluate().length == 4) await _enter(tester, 3, ' $_code ');
}

Future<void> _tap(WidgetTester tester, Finder target) async {
  await tester.ensureVisible(target);
  await tester.pumpAndSettle();
  await tester.tap(target);
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('首次设置优先于关闭注册，初始化只发送合同字段', (tester) async {
    final bridge = _Bridge(setup: true);
    await _mount(tester, bridge);
    expect(find.text('创建管理员'), findsOneWidget);
    expect(find.text('初始化码'), findsOneWidget);
    expect(find.byType(TextButton), findsNothing);
    expect(_field(tester, 3).obscureText, isTrue);
    expect(_field(tester, 3).autofillHints, isNull);
    await _tap(tester, _primary);
    expect(find.text('请输入初始化码'), findsOneWidget);
    expect(bridge.events, isEmpty);

    await _fill(tester);
    await _tap(tester, _primary);
    expect(bridge.bodies.single, {
      'Name': '小行',
      'Password': _password,
      'Code': _code,
    });
    expect(bridge.events, ['setup', 'refresh', 'navigate/chat']);
  });

  for (final mode in ['closed', 'unknown']) {
    testWidgets('$mode 只允许登录，键盘提交保留密码原文且不附带码', (tester) async {
      final bridge = _Bridge(mode: mode);
      await _mount(tester, bridge);
      expect(find.byType(TextButton), findsNothing);
      expect(_fields, findsNWidgets(2));
      expect(_field(tester, 0).autofillHints, [AutofillHints.username]);
      expect(_field(tester, 1).autofillHints, [AutofillHints.password]);
      expect(_field(tester, 1).obscureText, isTrue);
      await _tap(tester, find.byTooltip('显示密码'));
      expect(_field(tester, 1).obscureText, isFalse);
      await _tap(tester, find.byTooltip('隐藏密码'));
      await _enter(tester, 0, '  小行  ');
      await _enter(tester, 1, ' $_password ');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      expect(bridge.bodies.single, {
        'Name': '小行',
        'Password': ' $_password ',
        'Code': '',
      });
      expect(bridge.events, ['login', 'refresh', 'navigate/chat']);
    });
  }

  testWidgets('开放注册无需邀请码，使用新账号自动填充和独立的确认密码开关', (tester) async {
    final bridge = _Bridge(mode: 'open');
    await _mount(tester, bridge);
    await _tap(tester, find.text('注册新账号'));
    expect(_fields, findsNWidgets(3));
    expect(_field(tester, 0).autofillHints, [AutofillHints.newUsername]);
    expect(_field(tester, 1).autofillHints, [AutofillHints.newPassword]);
    expect(_field(tester, 2).autofillHints, [AutofillHints.newPassword]);
    expect(_field(tester, 2).textInputAction, TextInputAction.done);
    await _tap(tester, find.byTooltip('显示确认密码'));
    expect(_field(tester, 2).obscureText, isFalse);
    expect(_field(tester, 1).obscureText, isTrue);
    await _fill(tester);
    await _tap(tester, _primary);
    expect(bridge.bodies.single, {
      'Name': '小行',
      'Password': _password,
      'Code': '',
    });
    expect(bridge.events, ['register', 'refresh', 'navigate/chat']);
  });

  testWidgets('邀请注册要求非空邀请码，最后一项支持键盘提交', (tester) async {
    final bridge = _Bridge(mode: 'invite');
    await _mount(tester, bridge);
    await _tap(tester, find.text('使用邀请码注册'));
    expect(find.text('邀请码'), findsOneWidget);
    expect(_field(tester, 2).textInputAction, TextInputAction.next);
    expect(_field(tester, 3).autofillHints, isNull);
    expect(_field(tester, 3).obscureText, isTrue);
    await _fill(tester);
    await _enter(tester, 3, '   ');
    await _tap(tester, _primary);
    expect(find.text('请输入邀请码'), findsOneWidget);
    expect(bridge.events, isEmpty);
    await _enter(tester, 3, ' $_code ');
    await tester.testTextInput.receiveAction(TextInputAction.done);
    await tester.pumpAndSettle();
    expect(bridge.bodies.single, {
      'Name': '小行',
      'Password': _password,
      'Code': _code,
    });
    expect(bridge.events, ['register', 'refresh', 'navigate/chat']);
  });

  testWidgets('切换模式只保留用户名，登录不会复用邀请码', (tester) async {
    final bridge = _Bridge(mode: 'invite');
    await _mount(tester, bridge);
    await _tap(tester, find.text('使用邀请码注册'));
    await _fill(tester);
    await _tap(tester, find.byTooltip('显示密码'));
    await _tap(tester, find.text('已有账号？返回登录'));
    expect(_fields, findsNWidgets(2));
    expect(_field(tester, 0).controller!.text.trim(), '小行');
    expect(_field(tester, 1).controller!.text, isEmpty);
    expect(_field(tester, 1).obscureText, isTrue);
    await _tap(tester, find.text('使用邀请码注册'));
    expect(_field(tester, 3).controller!.text, isEmpty);
    await _tap(tester, find.text('已有账号？返回登录'));
    await _enter(tester, 1, _password);
    await _tap(tester, _primary);
    expect(bridge.events.first, 'login');
    expect(bridge.bodies.single['Code'], isEmpty);
  });

  testWidgets('用户名字符集、长度、新密码码点和字节上限、确认密码在本地校验', (tester) async {
    final bridge = _Bridge(mode: 'open');
    await _mount(tester, bridge);
    await _tap(tester, find.text('注册新账号'));
    await _fill(tester);
    for (final name in ['行', '小 行', 'x' * 41, '小@行']) {
      await _enter(tester, 0, name);
      await _tap(tester, _primary);
      expect(find.textContaining('2–40 个汉字'), findsOneWidget);
      expect(bridge.events, isEmpty);
    }
    // 40 code points, including an astral Han character.
    final suffix = '行' * 34;
    final name = '𠀀A._-9$suffix';
    await _enter(tester, 0, name);
    final short = '🙂' * 11;
    await _enter(tester, 1, ' $short ');
    await _tap(tester, _primary);
    expect(find.text('密码至少需要 12 个字符'), findsOneWidget);
    expect(find.text('两次输入的密码不一致'), findsOneWidget);
    await _enter(tester, 1, '字' * 171);
    await _tap(tester, _primary);
    expect(find.text('密码不能超过 512 字节'), findsOneWidget);
    expect(bridge.events, isEmpty);
    final limit = '🙂' * 128;
    await _enter(tester, 1, limit);
    await _enter(tester, 2, limit);
    await _tap(tester, _primary);
    expect(bridge.bodies.single['Name'], name);
    expect(bridge.bodies.single['Password'], limit);
  });

  testWidgets('失败后展示脱敏信息且允许修正，不接受非成功响应', (tester) async {
    final bridge = _Bridge()..respond = () async => throw Exception('请检查登录信息');
    await _mount(tester, bridge);
    await _tap(tester, _primary);
    expect(find.text('请输入密码'), findsOneWidget);
    await _fill(tester);
    await _tap(tester, _primary);
    expect(find.text('请检查登录信息'), findsOneWidget);
    expect(bridge.events, ['login']);
    expect(_field(tester, 1).enabled, isTrue);
    await _enter(tester, 1, 'a$_password');
    expect(find.text('请检查登录信息'), findsNothing);
    bridge.respond = () async => {'ok': false};
    await _tap(tester, _primary);
    expect(bridge.events, ['login', 'login']);
    expect(bridge.bodies.last['Password'], 'a$_password');
    bridge.respond = null;
    await _tap(tester, _primary);
    expect(bridge.events, [
      'login',
      'login',
      'login',
      'refresh',
      'navigate/chat',
    ]);
  });

  testWidgets('掩码密码整段替换时保留完整的表情、光标与确认密码', (tester) async {
    tester.platformDispatcher.brieflyShowPasswordTestValue = true;
    addTearDown(tester.platformDispatcher.resetBrieflyShowPassword);
    final bridge = _Bridge(mode: 'open');
    await _mount(tester, bridge);
    await _tap(tester, find.text('注册新账号'));
    await _enter(tester, 0, '新用户');
    for (final index in [1, 2]) {
      await _enter(tester, index, 'a' * (_password.length - 1));
      final controller = _field(tester, index).controller!;
      // Either half of an emoji may occupy the previous selection offset.
      controller.selection = TextSelection.collapsed(offset: index - 1);
      await tester.pump();
      await _enter(tester, index, _password);
      await tester.pump();
      expect(tester.takeException(), isNull);
      expect(controller.text, _password);
      expect(controller.selection.baseOffset, _password.length);
      expect(_field(tester, index).obscureText, isTrue);
      expect(_field(tester, index).showCursor, isTrue);
    }
    await _tap(tester, _primary);
    expect(bridge.bodies.single['Password'], _password);
    expect(bridge.events, ['register', 'refresh', 'navigate/chat']);
  });

  testWidgets('连点和请求中切换均受保护，完成刷新前不跳转', (tester) async {
    final accepted = Completer<Json>();
    final refreshed = Completer<Json>();
    final bridge = _Bridge(mode: 'open')
      ..respond = (() => accepted.future)
      ..reload = () => refreshed.future;
    await _mount(tester, bridge);
    await _fill(tester);
    final submit = tester.widget<FilledButton>(_primary).onPressed!;
    submit();
    submit();
    await tester.pump();
    expect(bridge.events, ['login']);
    expect(tester.widget<FilledButton>(_primary).onPressed, isNull);
    final toggle = tester.widget<TextButton>(find.byType(TextButton));
    expect(toggle.onPressed, isNull);
    expect(_field(tester, 0).enabled, isFalse);
    expect(find.byType(CircularProgressIndicator), findsOneWidget);
    accepted.complete({'ok': true});
    await tester.pump();
    await tester.pump();
    expect(bridge.events, ['login', 'refresh']);
    expect(_fields, findsNothing);
    expect(tester.widget<FilledButton>(_primary).onPressed, isNull);
    refreshed.complete({
      'User': {'ID': 1, 'Disabled': false},
    });
    await tester.pumpAndSettle();
    expect(bridge.events, ['login', 'refresh', 'navigate/chat']);
  });

  testWidgets('注册已成功但刷新失败时只重试刷新，不再消费邀请码', (tester) async {
    final bridge = _Bridge(mode: 'invite')
      ..reload = () async => throw Exception('暂时无法连接');
    await _mount(tester, bridge);
    await _tap(tester, find.text('使用邀请码注册'));
    await _fill(tester);
    await _tap(tester, _primary);
    expect(find.text('暂时无法连接'), findsOneWidget);
    expect(_fields, findsNothing);
    expect(bridge.events, ['register', 'refresh']);
    bridge.reload = null;
    await _tap(tester, find.text('重试刷新'));
    expect(bridge.events, ['register', 'refresh', 'refresh', 'navigate/chat']);
    expect(bridge.bodies, hasLength(1));
  });

  testWidgets('刷新没有有效会话时回到登录，可手动更新注册策略', (tester) async {
    final bridge = _Bridge(setup: true)
      ..reload = () async => {'Setup': false, 'Mode': 'closed', 'User': null};
    await _mount(tester, bridge);
    await _fill(tester);
    await _tap(tester, _primary);
    expect(bridge.events, ['setup', 'refresh']);
    expect(find.text('登录状态已失效，请重新登录。'), findsOneWidget);
    expect(find.byType(TextButton), findsNothing);
    expect(_fields, findsNWidgets(2));
    bridge.reload = () async => {'Setup': false, 'Mode': 'open', 'User': null};
    await _tap(tester, find.byTooltip('刷新账号状态'));
    expect(find.text('注册新账号'), findsOneWidget);
    expect(bridge.events, ['setup', 'refresh', 'refresh']);
  });

  testWidgets('换桥和卸载后不使用过期请求更新页面或跳转', (tester) async {
    final accepted = Completer<Json>();
    final old = _Bridge()..respond = () => accepted.future;
    await _mount(tester, old);
    await _fill(tester);
    await tester.tap(_primary);
    await tester.pump();
    final refreshed = Completer<Json>();
    final next = _Bridge()..reload = () => refreshed.future;
    await tester.pumpWidget(MaterialApp(home: AuthScreen(bridge: next)));
    accepted.complete({'ok': true});
    await tester.pumpAndSettle();
    expect(old.events, ['login']);
    expect(_field(tester, 0).controller!.text, isEmpty);
    await _fill(tester);
    await tester.tap(_primary);
    await tester.pump();
    expect(next.events, ['login', 'refresh']);
    await tester.pumpWidget(const SizedBox.shrink());
    refreshed.complete({
      'User': {'ID': 1},
    });
    await tester.pumpAndSettle();
    expect(next.events, ['login', 'refresh']);
    expect(tester.takeException(), isNull);
  });

  testWidgets('提交前已关闭邀请注册时丢弃旧表单，不改走登录接口', (tester) async {
    final bridge = _Bridge(mode: 'invite');
    await _mount(tester, bridge);
    await _tap(tester, find.text('使用邀请码注册'));
    await _fill(tester);
    bridge.state['Mode'] = 'closed';
    await _tap(tester, _primary);
    expect(bridge.events, isEmpty);
    expect(find.text('注册方式已变更，请重新确认。'), findsOneWidget);
    expect(_fields, findsNWidgets(2));
    expect(_field(tester, 1).controller!.text, isEmpty);
    expect(find.byType(TextButton), findsNothing);
  });

  testWidgets('刷新返回已停用账号时不跳转，并清除已提交的密码', (tester) async {
    final bridge = _Bridge()
      ..reload = () async => {
        'Setup': false,
        'Mode': 'closed',
        'User': {'ID': 1, 'Disabled': true},
      };
    await _mount(tester, bridge);
    await _fill(tester);
    await _tap(tester, _primary);
    expect(bridge.events, ['login', 'refresh']);
    expect(_field(tester, 1).controller!.text, isEmpty);
    expect(_field(tester, 1).enabled, isTrue);
    expect(find.text('登录状态已失效，请重新登录。'), findsOneWidget);
  });

  testWidgets('键盘下一项从密码移到确认密码和邀请码，不提前提交', (tester) async {
    final bridge = _Bridge(mode: 'invite');
    await _mount(tester, bridge);
    await _tap(tester, find.text('使用邀请码注册'));
    await _enter(tester, 1, _password);
    for (final index in [2, 3]) {
      await tester.testTextInput.receiveAction(TextInputAction.next);
      await tester.pumpAndSettle();
      expect(_field(tester, index).focusNode!.hasFocus, isTrue);
    }
    expect(bridge.events, isEmpty);
  });

  testWidgets('桌面窗口下表单限宽且居中', (tester) async {
    await _mount(tester, _Bridge(), size: const Size(1280, 800));
    final card = find.byType(Card);
    expect(tester.getSize(card).width, lessThanOrEqualTo(438));
    expect(tester.getCenter(card).dx, closeTo(640, 1));
    expect(tester.takeException(), isNull);
  });

  testWidgets('320×568 手机键盘收起前后均可滚动提交首次设置', (tester) async {
    final bridge = _Bridge(setup: true);
    await _mount(tester, bridge, size: const Size(320, 568));
    tester.view.viewInsets = const FakeViewPadding(bottom: 240);
    addTearDown(tester.view.resetViewInsets);
    await tester.pumpAndSettle();
    await _tap(tester, _primary);
    final error = tester.getRect(find.textContaining('2–40 个汉字'));
    expect(error.top, greaterThanOrEqualTo(0));
    expect(error.bottom, lessThanOrEqualTo(568 - 240));
    await _fill(tester);
    await tester.ensureVisible(_primary);
    await tester.pumpAndSettle();
    expect(_primary.hitTestable(), findsOneWidget);
    expect(tester.takeException(), isNull);
    tester.view.resetViewInsets();
    await tester.pumpAndSettle();
    await _tap(tester, _primary);
    expect(bridge.events, ['setup', 'refresh', 'navigate/chat']);
    expect(tester.takeException(), isNull);
  });
}
