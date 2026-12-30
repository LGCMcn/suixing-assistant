import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import 'fixture.dart';

void main() {
  late FakeBridge bridge;
  setUp(() {
    bridge = FakeBridge();
    bridge.handlers['chat/list'] = (_) => page([thread('甲'), thread('乙')]);
    bridge.handlers['chat/read'] = (body) => snapshot(
      thread(body['ID']), [turn('t', '回复${body['ID']}')],
    );
  });

  testWidgets('分页防双击，失败重试保留游标，去重并在末页停止', (tester) async {
    final second = Completer<Json>();
    bridge.handlers['chat/list'] = (body) =>
        body['Cursor'] == '' ? page([thread('甲')], 'p2') : second.future;
    await mount(tester, bridge);
    await tapIcon(tester, '历史对话');
    await tester.tap(find.text('加载更多'));
    await tester.tap(find.text('加载更多'));
    await tester.pump();
    expect(bridge.calls('chat/list'), [{'Cursor': ''}, {'Cursor': 'p2'}]);
    second.completeError(Exception('无法连接'));
    await tester.pump();
    expect(find.text('记录甲'), findsOneWidget);
    bridge.handlers['chat/list'] = (_) => page([thread('甲'), thread('乙')]);
    await press(tester, find.text('重试'));
    expect(bridge.calls('chat/list').last, {'Cursor': 'p2'});
    expect(find.text('记录甲'), findsOneWidget);
    expect(find.text('加载更多'), findsNothing);
    await press(tester, find.text('记录乙'));
    expect(bridge.calls('chat/read').single, {'ID': '乙'});
    expect(find.text('回复乙'), findsOneWidget);
  });

  testWidgets('旧列表和旧历史响应均不覆盖后来的选择', (tester) async {
    final list = Completer<Json>();
    final read = Completer<Json>();
    bridge.handlers['chat/list'] = (_) => list.future;
    await mount(tester, bridge);
    await tapIcon(tester, '历史对话');
    await tapIcon(tester, '返回对话');
    bridge.handlers['chat/list'] = (_) => page([thread('甲'), thread('乙')]);
    await tapIcon(tester, '历史对话');
    list.complete(page([thread('旧')]));
    await tester.pump();
    expect(find.text('记录旧'), findsNothing);
    bridge.handlers['chat/read'] = (_) => read.future;
    await press(tester, find.text('记录甲'));
    bridge.handlers['chat/read'] = (_) => snapshot(thread('乙'), [turn('2', '回复乙')]);
    await openThread(tester, '乙');
    read.complete(snapshot(thread('甲'), [turn('1', '回复甲')]));
    await tester.pump();
    expect(find.text('回复乙'), findsOneWidget);
    expect(find.text('回复甲'), findsNothing);
  });

  testWidgets('恢复历史使用原连接，保留失败、停止和中断信息', (tester) async {
    final item = {...thread('既有', model: '青松'), 'ProfileID': 'B'};
    bridge.handlers['chat/list'] = (_) => page([item]);
    bridge.handlers['chat/read'] = (_) => snapshot(item, [
      turn('1', '第一段', status: 'failed', issue: '稍后再试'),
      turn('2', '已收到的内容', status: 'stopped'),
      turn('3', '', status: 'interrupted', issue: '服务重启'),
    ]);
    await mount(tester, bridge);
    await openThread(tester, '既有');
    expect(find.text('回答失败 · 稍后再试'), findsOneWidget);
    expect(find.text('已停止'), findsOneWidget);
    expect(find.text('已收到的内容'), findsOneWidget);
    expect(find.text('回答中断 · 服务重启'), findsOneWidget);
    expect(bridge.calls('chat/watch'), isEmpty);
    bridge.handlers['chat/send'] = (_) => {'ThreadID': '既有', 'TurnID': '4'};
    bridge.handlers['chat/watch'] = (_) => {'Turn': turn('4', '第四段')};
    await send(tester, '再聊');
    expect(bridge.calls('chat/send').single, {
      'ID': '既有', 'ProfileID': 'B', 'Model': '青松', 'Text': '再聊',
      'RequestID': '00000000-0000-4000-8000-000000000001',
    });
  });

  testWidgets('只读历史与 50 轮上限均禁止继续发送，可新建', (tester) async {
    final old = thread('旧', model: '已移除');
    bridge.handlers['chat/list'] = (_) => page([old, thread('满')]);
    bridge.handlers['chat/read'] = (_) => snapshot(old, [turn('1', '仍能读到')]);
    await mount(tester, bridge);
    await openThread(tester, '旧');
    expect(find.textContaining('只读'), findsOneWidget);
    expect(find.text('仍能读到'), findsOneWidget);
    expect(find.byType(TextField), findsNothing);
    bridge.handlers['chat/read'] = (_) => snapshot(
      thread('满'), List.generate(50, (i) => turn('$i', '第$i段')),
    );
    await openThread(tester, '满');
    expect(find.textContaining('50 轮'), findsOneWidget);
    expect(find.byType(TextField), findsNothing);
    await tapIcon(tester, '新对话');
    expect(find.byType(TextField), findsOneWidget);
    expect(bridge.calls('chat/send'), isEmpty);
  });

  testWidgets('删除须确认且防双击，成功才移除当前对话，生成中不能删除', (tester) async {
    final deleted = Completer<Json>();
    bridge.handlers['chat/list'] =
        (_) => page([thread('甲'), thread('忙', active: 'running')]);
    bridge.handlers['chat/delete'] = (_) => deleted.future;
    await mount(tester, bridge);
    await openThread(tester, '甲');
    await tapIcon(tester, '历史对话');
    expect(find.byTooltip('删除对话'), findsOneWidget);
    await tapIcon(tester, '删除对话');
    await press(tester, find.text('取消'));
    expect(bridge.calls('chat/delete'), isEmpty);
    await tapIcon(tester, '删除对话');
    await tester.tap(find.text('确认删除'));
    await tester.tap(find.text('确认删除'));
    await tester.pump();
    expect(bridge.calls('chat/delete').single, {'ID': '甲'});
    expect(find.text('记录甲'), findsOneWidget);
    deleted.complete({'ok': true});
    await tester.pump();
    await tester.pump();
    expect(find.text('记录甲'), findsNothing);
    expect(find.text('记录忙'), findsOneWidget);
    await tapIcon(tester, '返回对话');
    expect(find.text('回复甲'), findsNothing);
    expect(find.text('新对话'), findsOneWidget);
    expect(bridge.calls('chat/read'), hasLength(1));
  });

  testWidgets('删除冲突保留条目，读失败可手动恢复', (tester) async {
    bridge.handlers['chat/list'] = (_) => page([thread('甲')]);
    bridge.handlers['chat/delete'] = (_) => throw Exception('请先停止回答');
    bridge.handlers['chat/read'] = (_) => throw Exception('网络中断');
    await mount(tester, bridge);
    await tapIcon(tester, '历史对话');
    await tapIcon(tester, '删除对话');
    await press(tester, find.text('确认删除'));
    expect(bridge.notices.single, contains('请先停止回答'));
    await press(tester, find.text('记录甲'));
    expect(find.byType(TextField), findsNothing);
    bridge.handlers['chat/read'] = (_) => snapshot(thread('甲'), [turn('1', '已恢复')]);
    await press(tester, find.text('重试'));
    expect(find.text('已恢复'), findsOneWidget);
    expect(bridge.calls('chat/stop'), isEmpty);
  });
}
