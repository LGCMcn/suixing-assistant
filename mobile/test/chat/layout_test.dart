import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/screens/chat_screen.dart';
import 'fixture.dart';

void main() {
  testWidgets('小屏安全区、软键盘、大字体和无空格长文本保持可操作', (tester) async {
    final view = tester.view;
    view.devicePixelRatio = 1;
    view.physicalSize = const Size(320, 568);
    view.padding = const FakeViewPadding(top: 24, bottom: 24);
    addTearDown(view.reset);

    final bridge = FakeBridge();
    final item = {...thread('小屏'), 'Title': '标题' * 60};
    final content = 'x' * 65536;
    bridge.handlers['chat/list'] = (_) => page([item]);
    bridge.handlers['chat/read'] = (_) => snapshot(item, [turn('1', content)]);
    await tester.pumpWidget(MaterialApp(
      theme: ThemeData(splashFactory: InkRipple.splashFactory),
      builder: (context, child) => MediaQuery(
        data: MediaQuery.of(context).copyWith(textScaler: TextScaler.linear(1.6)),
        child: child!,
      ),
      home: ChatScreen(bridge: bridge),
    ));
    await tester.pump();
    expect(tester.getTopLeft(find.byTooltip('历史对话')).dy, greaterThanOrEqualTo(24));
    expect(tester.getBottomRight(find.byTooltip('发送')).dy, lessThanOrEqualTo(544));
    await tapIcon(tester, '历史对话');
    await press(tester, find.text(item['Title'] as String));
    expect(find.text(content), findsOneWidget);
    expect(tester.takeException(), isNull);

    view.padding = const FakeViewPadding(top: 24);
    view.viewInsets = const FakeViewPadding(bottom: 260);
    await tester.enterText(find.byType(TextField), '准备分行\n' * 10);
    await tester.pumpAndSettle();
    final send = tester.getRect(find.byTooltip('发送'));
    expect(send.bottom, lessThanOrEqualTo(308));
    expect(send.top, greaterThanOrEqualTo(24));
    expect(find.byTooltip('发送').hitTestable(), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('窄屏可查看长模型名，错误内容换行仍可操作', (tester) async {
    tester.view.devicePixelRatio = 1;
    tester.view.physicalSize = const Size(360, 640);
    addTearDown(tester.view.reset);
    final bridge = FakeBridge();
    final name = 'model-' * 26;
    bridge.state['Profiles'] = [profile('A', name, preferred: true)];
    bridge.handlers['chat/send'] = (_) => throw Exception('稍后再试' * 28);
    await mount(tester, bridge);
    await press(tester, find.text('连接A · $name'));
    expect(find.text(name), findsOneWidget);
    await press(tester, find.text(name));
    await send(tester, '第一行\n第二行');
    expect(bridge.calls('chat/send').single['Text'], '第一行\n第二行');
    expect(find.text('查看历史'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}
