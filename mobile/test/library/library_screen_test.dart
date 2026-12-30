import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import '../../lib/screens/library_screen.dart';

const _text = '模拟文本\n🌱  ';
const _file = {
  'ID': 'f1',
  'Name': '样例.txt',
  'Size': 19,
  'SHA256': '51ba297bc8f1cb4bd9d359bf62ad8308e6b69bdf820803344bca90f8a8800072',
  'Updated': 1700000000,
};
final _upload = {
  'Name': _file['Name'],
  'Data': base64Encode(utf8.encode(_text)),
};
final _read = {..._upload, 'SHA256': _file['SHA256']};

Json _memory(String text) => {'ID': 'm1', 'Text': text, 'Updated': 1700000000};
Json _list([Json? item]) => {
  'Items': [if (item != null) item],
};

class _Bridge implements AppBridge, DraftBridge {
  _Bridge(this.steps) {
    // 页面会捕获请求异常，在回调外核对全部接口、顺序和请求体。
    addTearDown(() {
      expect(calls, [
        for (final (path, body, _) in steps) {path: body},
      ]);
    });
  }

  final List<(String, Json, FutureOr<Json>)> steps;
  final calls = <Map<String, Json>>[];
  final drafts = <(String, String)>[];
  final notices = <String>[];

  @override
  final Json state = {
    'User': {'ID': 1},
  };

  @override
  Rpc get api => (path, body) async {
    calls.add({path: Json.of(body)});
    return steps[calls.length - 1].$3;
  };

  @override
  void openDraft(String page, String text) => drafts.add((page, text));

  @override
  String takeDraft() => '';

  @override
  void notify(String message) => notices.add(message);

  @override
  void navigate(String page) => fail('意外跳转到 $page');

  @override
  Future<Json> refresh() async => state;

  @override
  String newRequestId() => throw UnsupportedError('unexpected');
}

Future<void> _mount(WidgetTester tester, _Bridge bridge) async {
  await tester.pumpWidget(
    MaterialApp(
      theme: ThemeData(splashFactory: InkRipple.splashFactory),
      home: LibraryScreen(bridge: bridge),
    ),
  );
  await tester.pumpAndSettle();
}

Future<void> _tap(WidgetTester tester, String label) async {
  final target = find.text(label);
  await tester.ensureVisible(target);
  await tester.tap(target);
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('新建记忆按 UTF-8 字节限长，查看后编辑沿用原编号', (tester) async {
    const first = '模拟偏好';
    const edited = '模拟偏好\n第二行';
    final bridge = _Bridge([
      ('memory/list', {}, _list()),
      ('memory/save', {'ID': '', 'Text': first}, {'ID': 'm1'}),
      ('memory/list', {}, _list(_memory(first))),
      ('memory/save', {'ID': 'm1', 'Text': edited}, {'ID': 'm1'}),
      ('memory/list', {}, _list(_memory(edited))),
    ]);
    await _mount(tester, bridge);
    await _tap(tester, '新建记忆');
    final field = find.byType(TextField);
    await tester.enterText(field, '测' * 667);
    await tester.pump();
    await _tap(tester, '保存');
    expect(find.text('记忆不能超过 2000 字节。'), findsOneWidget);
    expect(bridge.calls, hasLength(1));

    await tester.enterText(field, first);
    await tester.pump();
    await _tap(tester, '保存');
    await _tap(tester, first);
    expect(find.text(first), findsOneWidget);
    await _tap(tester, '编辑记忆');
    expect(tester.widget<TextField>(field).controller!.text, first);
    await tester.enterText(field, edited);
    await _tap(tester, '保存');
    expect(find.text(edited), findsOneWidget);
    expect(find.text(first), findsNothing);
    await _tap(tester, edited);
    expect(bridge.drafts, isEmpty);
    await _tap(tester, '带入对话草稿');
    expect(bridge.drafts, [('chat', edited)]);
  });

  testWidgets('文本文件保留换行和空白，保存后刷新失败仅重试列表，点选后才交接草稿', (tester) async {
    final bridge = _Bridge([
      ('memory/list', {}, _list()),
      ('files/list', {}, _list()),
      ('files/put', _upload, {'ID': 'f1'}),
      ('files/list', {}, {'Items': null}),
      ('files/list', {}, _list(_file)),
      ('files/read', {'ID': 'f1'}, _read),
    ]);
    await _mount(tester, bridge);
    await _tap(tester, '小文件');
    await _tap(tester, '新建文本文件');
    final fields = find.byType(TextField);
    await tester.enterText(fields.first, '  样例.txt  ');
    await tester.enterText(fields.last, _text);
    await tester.pump();
    expect(find.text('19 / 20480 字节 · UTF-8'), findsOneWidget);
    await _tap(tester, '保存');
    expect(bridge.notices, ['已保存小文件']);
    expect(find.text('无法读取列表，请刷新重试。'), findsOneWidget);
    await _tap(tester, '重试');
    await _tap(tester, '样例.txt');
    expect(find.text(_text), findsOneWidget);
    expect(bridge.drafts, isEmpty);
    await _tap(tester, '带入对话草稿');
    expect(bridge.drafts, [('chat', _text)]);
  });

  testWidgets('文件版本变化、长度不符或非 UTF-8 时不展示预览或草稿入口', (tester) async {
    final invalid = base64Encode(List.filled(19, 0xff));
    final bridge = _Bridge([
      ('memory/list', {}, _list()),
      ('files/list', {}, _list(_file)),
      ('files/read', {'ID': 'f1'}, {..._read, 'SHA256': '0' * 64}),
      ('files/read', {'ID': 'f1'}, {..._read, 'Data': 'YQ=='}),
      ('files/read', {'ID': 'f1'}, {..._read, 'Data': invalid}),
    ]);
    await _mount(tester, bridge);
    await _tap(tester, '小文件');
    for (final error in [
      '文件信息已变更，请刷新后重新打开。',
      '文件数据不完整，请刷新重试。',
      '无法预览此文件，请使用 UTF-8 文本文件。',
    ]) {
      await _tap(tester, '样例.txt');
      expect(find.text(error), findsOneWidget);
      expect(find.text('带入对话草稿'), findsNothing);
      expect(find.text(_text), findsNothing);
    }
    expect(bridge.drafts, isEmpty);
  });

  for (final files in [false, true]) {
    final kind = files ? '小文件' : '记忆';
    final path = files ? 'files' : 'memory';
    final item = files ? _file : _memory('模拟偏好');
    testWidgets('删除$kind，取消不发请求，确认后刷新', (tester) async {
      final bridge = _Bridge([
        if (files) ('memory/list', {}, _list()),
        ('$path/list', {}, _list(item)),
        ('$path/delete', {'ID': item['ID']}, {'ok': true}),
        ('$path/list', {}, _list()),
      ]);
      await _mount(tester, bridge);
      if (files) await _tap(tester, '小文件');
      final before = bridge.calls.length;
      final remove = find.byTooltip('删除$kind');
      await tester.tap(remove);
      await tester.pumpAndSettle();
      expect(
        find.widgetWithText(AlertDialog, files ? '样例.txt' : '模拟偏好'),
        findsOneWidget,
      );
      await _tap(tester, '取消');
      expect(bridge.calls, hasLength(before));
      await tester.tap(remove);
      await tester.pumpAndSettle();
      expect(bridge.calls, hasLength(before));
      await _tap(tester, '确认删除');
      expect(remove, findsNothing);
      expect(bridge.notices, ['已删除$kind']);
    });
  }

  testWidgets('切换账号时清空编辑器，忽略原账号延迟返回的保存结果', (tester) async {
    final pending = Completer<Json>();
    final bridge = _Bridge([
      ('memory/list', {}, _list()),
      ('memory/save', {'ID': '', 'Text': '甲的草稿'}, pending.future),
      ('memory/list', {}, _list(_memory('乙的记忆'))),
    ]);
    await _mount(tester, bridge);
    await _tap(tester, '新建记忆');
    await tester.enterText(find.byType(TextField), '甲的草稿');
    await tester.tap(find.text('保存'));
    await tester.pump();
    expect(bridge.calls, hasLength(2));

    bridge.state['User'] = {'ID': 2};
    await _mount(tester, bridge);
    expect(find.byType(TextField), findsNothing);
    expect(find.text('乙的记忆'), findsOneWidget);
    pending.complete({'ID': 'old'});
    await tester.pumpAndSettle();
    expect(bridge.notices, isEmpty);
    expect(find.text('乙的记忆'), findsOneWidget);
    await _tap(tester, '新建记忆');
    expect(
      tester.widget<TextField>(find.byType(TextField)).controller!.text,
      isEmpty,
    );
  });
}
